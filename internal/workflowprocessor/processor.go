// Package workflowprocessor executes the supported nodes of a pinned workflow
// version. Each attempted node is represented by a durable operation; candidate
// state is advanced only after the operation result has been saved.
package workflowprocessor

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"avda/internal/domain"
	"avda/internal/files"
	"avda/internal/integrations/javdb"
	"avda/internal/integrations/javlibrary"
	"avda/internal/integrations/mediaserver"
	"avda/internal/integrations/notion"
	"avda/internal/integrations/subtitlecat"
	"avda/internal/metadata"
	"avda/internal/store"
	"avda/internal/workflowscan"
)

// Processor runs workflow steps sequentially for one scanned file. The supplied
// store and service clients are server-owned; workflow JSON never supplies roots,
// credentials, or endpoints.
type Processor struct {
	store    candidateStore
	executor nodeExecutor
	locksMu  sync.Mutex
	locks    map[string]*candidateLock
}

type candidateLock struct {
	semaphore chan struct{}
	refs      int
}

// candidateStore is the durable surface used by the workflow engine. Keeping it
// as an interface also lets the confirmation boundary be tested without a DB.
type candidateStore interface {
	Settings() (domain.Settings, error)
	CreateOperation(store.NewOperation) (domain.Operation, error)
	StartOperation(string) error
	FinishOperation(string, string, string, string, json.RawMessage) error
	GetOperation(string) (domain.Operation, error)
	UpdateWorkflowCandidate(string, string, string, string, string) error
	SetWorkflowCandidateIdentity(string, string) error
	UpdateOperationProgress(string, json.RawMessage) error
}

type nodeExecutor interface {
	Prepare(context.Context, store.WorkflowStep, nodeContext) (json.RawMessage, string, error)
	Execute(context.Context, store.WorkflowStep, string, json.RawMessage, nodeContext) (executionResult, error)
}

type executionResult struct {
	JSON            json.RawMessage
	NeedsReview     bool
	ReviewMessage   string
	ReviewErrorCode string
}

type nodeContext struct {
	Workflow     store.Workflow
	Run          store.WorkflowRun
	Source       workflowscan.Candidate
	Candidate    store.WorkflowCandidate
	Identity     string
	IdentityOnly bool
	Settings     domain.Settings
	Metadata     *metadata.Result
	Preview      *previewState
	Receipt      *files.Receipt
}

type subtitleSearchOperationInput struct {
	Number     string `json:"number"`
	Root       string `json:"root"`
	VideoPath  string `json:"video_path"`
	SkipReason string `json:"skip_reason,omitempty"`
}

type subtitleSearchOperationResult struct {
	Number     string `json:"number"`
	Root       string `json:"root"`
	VideoPath  string `json:"video_path"`
	Skipped    bool   `json:"skipped,omitempty"`
	SkipReason string `json:"skip_reason,omitempty"`
	subtitlecat.SearchResult
}

type previewState struct {
	OperationID  string
	Request      files.Request
	Metadata     metadata.Metadata
	Plan         files.Plan
	IdentityOnly bool
}

// New creates an executor backed by the application's durable store and configured integrations.
func New(st *store.Store, coordinator metadata.Coordinator, fileConfig files.Config, notionClient *notion.Client) *Processor {
	return NewWithIntegrations(st, coordinator, fileConfig, notionClient, nil, nil)
}

// NewWithIntegrations adds workflow-owned external actions while preserving
// New's original constructor for callers that only use built-in nodes.
func NewWithIntegrations(st *store.Store, coordinator metadata.Coordinator, fileConfig files.Config, notionClient *notion.Client, mediaServer mediaserver.FileIndexer, javdbManager *javdb.SessionManager) *Processor {
	return NewWithJavLibrary(st, coordinator, fileConfig, notionClient, mediaServer, javdbManager, nil)
}

// NewWithJavLibrary wires the optional JavLibrary collection adapter into
// workflow execution. Existing integrations remain independently selectable.
type notionWorkflowClient interface {
	Configured() bool
	UpsertByNumber(context.Context, notion.WritableRecord) (notion.SyncResult, error)
}

func NewWithJavLibrary(st *store.Store, coordinator metadata.Coordinator, fileConfig files.Config, notionClient notionWorkflowClient, mediaServer mediaserver.FileIndexer, javdbManager *javdb.SessionManager, javlibraryManager *javlibrary.Manager) *Processor {
	return NewWithJavLibraryAndSubtitles(st, coordinator, fileConfig, notionClient, mediaServer, javdbManager, javlibraryManager, nil)
}

// NewWithJavLibraryAndSubtitles wires optional service connections into workflow execution.
func NewWithJavLibraryAndSubtitles(st *store.Store, coordinator metadata.Coordinator, fileConfig files.Config, notionClient notionWorkflowClient, mediaServer mediaserver.FileIndexer, javdbManager *javdb.SessionManager, javlibraryManager *javlibrary.Manager, subtitles subtitlecat.Provider) *Processor {
	if st == nil {
		return &Processor{}
	}
	return &Processor{
		store: st,
		executor: serviceExecutor{
			store: st, coordinator: coordinator, fileConfig: fileConfig,
			notionClient: notionClient,
			mediaServer:  mediaServer, javdbManager: javdbManager,
			javlibraryManager: javlibraryManager,
			subtitles:         subtitles,
		},
	}
}

func newProcessor(st candidateStore, executor nodeExecutor) *Processor {
	return &Processor{store: st, executor: executor, locks: make(map[string]*candidateLock)}
}

// ProcessCandidate executes workflow steps in order. A confirm step pauses with
// candidate status needs_confirmation. The caller resumes it by setting status
// to pending while leaving CurrentStep set to the confirmed step ID.
func (p *Processor) ProcessCandidate(ctx context.Context, workflow store.Workflow, run store.WorkflowRun, source workflowscan.Candidate, item store.WorkflowCandidate) error {
	if p == nil || p.store == nil || p.executor == nil {
		return errors.New("workflow processor is not configured")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if item.ID == "" || run.ID == "" || workflow.ID == "" || run.WorkflowID != workflow.ID || item.RunID != run.ID {
		return errors.New("workflow candidate does not belong to the supplied run")
	}
	if run.Source == "release_watch" && workflow.Trigger != "release_watch" {
		return p.failCandidate(item, item.CurrentStep, item.OperationID, errors.New("release event requires a release-watch workflow"))
	}
	if workflow.Trigger == "release_watch" && run.Source != "release_watch" {
		return p.failCandidate(item, item.CurrentStep, item.OperationID, errors.New("release-watch workflow can only process release events"))
	}
	switch item.Status {
	case "succeeded", "failed", "cancelled", "skipped", "needs_review":
		return nil
	case "", "discovered", "pending", "running", "needs_confirmation":
	default:
		return p.failCandidate(item, item.CurrentStep, item.OperationID, fmt.Errorf("unsupported candidate status %q", item.Status))
	}
	if len(workflow.Steps) == 0 {
		return p.failCandidate(item, "", "", errors.New("workflow has no steps"))
	}

	// Two scheduler callbacks could otherwise both observe a pending
	// confirmation and execute the same step. Lock by candidate so unrelated
	// media can still make progress concurrently.
	unlock, err := p.lockCandidate(ctx, item.ID)
	if err != nil {
		return err
	}
	defer unlock()

	identity := metadata.NormalizeNumber(item.Identity)
	if identity == "" {
		identity = metadata.NormalizeNumber(source.JAVNumber)
		if identity != "" {
			if err := p.store.SetWorkflowCandidateIdentity(item.ID, identity); err != nil {
				return err
			}
			item.Identity = identity
		}
	}
	if identity == "" && run.Source != "release_watch" {
		return p.pauseForReview(item, firstStepID(workflow), "", "未能从文件名中可靠识别作品编号，请先人工补全编号")
	}

	settings, err := p.store.Settings()
	if err != nil {
		return p.failCandidate(item, "", item.OperationID, fmt.Errorf("读取整理设置失败: %w", err))
	}

	confirmedStep := ""
	if item.Status == "pending" {
		confirmedStep = item.CurrentStep
	}
	checkpointIndex := -1
	for i, step := range workflow.Steps {
		if step.ID == item.CurrentStep {
			checkpointIndex = i
			break
		}
	}
	state := nodeContext{
		Workflow: workflow, Run: run, Source: source, Candidate: item,
		Identity: identity, Settings: settings,
	}
	lastOperationID := ""

	for stepIndex, step := range workflow.Steps {
		if err := ctx.Err(); err != nil {
			return p.failCandidate(item, step.ID, lastOperationID, err)
		}
		if !supportedStep(step.Kind) {
			return p.pauseForReview(item, step.ID, lastOperationID, "工作流包含当前版本不支持的节点类型："+step.Kind)
		}
		if step.Mode != "automatic" && step.Mode != "confirm" {
			return p.failCandidate(item, step.ID, lastOperationID, fmt.Errorf("workflow step %q has invalid mode %q", step.ID, step.Mode))
		}
		if identity == "" && step.Kind != "release_list.add" && step.Kind != "release_list.remove" {
			return p.pauseForReview(item, step.ID, lastOperationID, "此发现没有可用番号；请补充番号后再执行需要番号的流程步骤")
		}

		// If a prior attempt saved an operation but crashed before advancing the
		// candidate, trust only a terminal successful operation for this exact step.
		if item.CurrentStep == step.ID && item.OperationID != "" {
			prior, getErr := p.store.GetOperation(item.OperationID)
			if getErr == nil && prior.Kind == step.Kind && prior.Status == "succeeded" {
				if err := absorbResult(step.Kind, prior, &state); err != nil {
					return p.pauseForReview(item, step.ID, prior.ID, err.Error())
				}
				lastOperationID = prior.ID
				if err := p.store.UpdateWorkflowCandidate(item.ID, "running", step.ID, prior.ID, ""); err != nil {
					return err
				}
				item.OperationID, item.CurrentStep = prior.ID, step.ID
				continue
			}
			if getErr == nil && prior.Kind == step.Kind && prior.Status == "needs_review" {
				message := prior.ErrorMessage
				if message == "" {
					message = "此操作需要人工检查后才能继续"
				}
				return p.pauseForReview(item, step.ID, prior.ID, message)
			}
			if getErr == nil && prior.Kind == step.Kind && (prior.Status == "failed" || prior.Status == "cancelled") {
				message := prior.ErrorMessage
				if message == "" {
					message = "此前的操作已失败；请检查后再手动恢复"
				}
				return p.failCandidate(item, step.ID, prior.ID, errors.New(message))
			}
			if getErr == nil && prior.Kind == step.Kind && (prior.Status == "pending" || prior.Status == "running") && item.Status == "running" {
				return p.failCandidate(item, step.ID, prior.ID, errors.New("此前的操作未正常结束；请检查操作记录后再手动恢复"))
			}
		}

		// Human approval is explicit and is consumed only for the exact current
		// step. Repeated scheduling cannot silently authorize a later confirm node.
		alreadyPassed := checkpointIndex >= 0 && stepIndex < checkpointIndex
		if step.Mode == "confirm" && confirmedStep != step.ID && !alreadyPassed {
			return p.pauseForConfirmation(item, step.ID, lastOperationID)
		}

		operationInput, reviewMessage, prepareErr := p.executor.Prepare(ctx, step, state)
		if prepareErr != nil {
			return p.failCandidate(item, step.ID, lastOperationID, fmt.Errorf("准备 %s 节点失败: %w", step.Kind, prepareErr))
		}
		if reviewMessage != "" {
			return p.pauseForReview(item, step.ID, lastOperationID, reviewMessage)
		}
		if len(operationInput) == 0 || !json.Valid(operationInput) {
			return p.failCandidate(item, step.ID, lastOperationID, errors.New("workflow node produced invalid operation input"))
		}

		groupID := item.ID
		attempt := item.StepAttempts[step.ID]
		idempotencyKey := operationIdempotencyKey(workflow, run, item, step, attempt)
		if step.Kind == "files.apply" {
			var applyInput fileApplyOperationInput
			if err := json.Unmarshal(operationInput, &applyInput); err != nil || applyInput.PreviewOperationID == "" || applyInput.Plan.Version == "" {
				return p.pauseForReview(item, step.ID, lastOperationID, "提交整理前需要一份有效且成功的预览")
			}
			groupID = applyInput.PreviewOperationID
			idempotencyKey = "files.apply:" + applyInput.PreviewOperationID + ":" + applyInput.Plan.Version
		}
		operation, err := p.store.CreateOperation(store.NewOperation{
			Kind: step.Kind, MediaKey: identity, WorkflowCandidateID: item.ID, GroupID: groupID,
			IdempotencyKey: idempotencyKey,
			Input:          operationInput, MaxAttempts: 1,
		})
		if err != nil {
			return p.failCandidate(item, step.ID, lastOperationID, fmt.Errorf("保存 %s 操作失败: %w", step.Kind, err))
		}
		lastOperationID = operation.ID

		if operation.Status == "succeeded" {
			if err := absorbResult(step.Kind, operation, &state); err != nil {
				return p.pauseForReview(item, step.ID, operation.ID, err.Error())
			}
			if err := p.store.UpdateWorkflowCandidate(item.ID, "running", step.ID, operation.ID, ""); err != nil {
				return err
			}
			item.OperationID, item.CurrentStep = operation.ID, step.ID
			continue
		}
		if operation.Status == "needs_review" {
			message := operation.ErrorMessage
			if message == "" {
				message = "此操作需要人工检查后才能继续"
			}
			return p.pauseForReview(item, step.ID, operation.ID, message)
		}
		if operation.Status == "failed" || operation.Status == "cancelled" {
			message := operation.ErrorMessage
			if message == "" {
				message = "此前的操作已失败；请检查后再重试"
			}
			return p.failCandidate(item, step.ID, operation.ID, errors.New(message))
		}
		if operation.Status != "pending" {
			return p.failCandidate(item, step.ID, operation.ID, fmt.Errorf("operation is in unrecoverable status %q", operation.Status))
		}

		if err := p.store.UpdateWorkflowCandidate(item.ID, "running", step.ID, operation.ID, ""); err != nil {
			return err
		}
		if err := p.store.StartOperation(operation.ID); err != nil {
			current, getErr := p.store.GetOperation(operation.ID)
			if getErr == nil && current.Status == "succeeded" {
				if absorbErr := absorbResult(step.Kind, current, &state); absorbErr != nil {
					return p.pauseForReview(item, step.ID, current.ID, absorbErr.Error())
				}
				item.OperationID, item.CurrentStep = current.ID, step.ID
				continue
			}
			return p.failCandidate(item, step.ID, operation.ID, fmt.Errorf("启动 %s 操作失败: %w", step.Kind, err))
		}

		result, executeErr := p.executor.Execute(ctx, step, operation.ID, operationInput, state)
		if executeErr != nil {
			message := executeErr.Error()
			if ctx.Err() != nil {
				current, getErr := p.store.GetOperation(operation.ID)
				if getErr == nil && current.Status == "cancelled" {
					return ctx.Err()
				}
				message = "工作流节点已取消或超时，请检查操作记录后再手动恢复"
			}
			_ = p.store.FinishOperation(operation.ID, "failed", "workflow_step_failed", message, result.JSON)
			return p.failCandidate(item, step.ID, operation.ID, errors.New(message))
		}
		if len(result.JSON) == 0 && result.NeedsReview {
			// Review outcomes such as an ambiguous Notion write or a stale apply
			// plan may have no structured payload. Preserve their specific review
			// code instead of replacing it with result_invalid.
			result.JSON = json.RawMessage(`{}`)
		} else if len(result.JSON) == 0 || !json.Valid(result.JSON) {
			result = executionResult{ReviewErrorCode: "result_invalid", ReviewMessage: "节点结果无法解析，请检查操作记录"}
		}
		if result.NeedsReview {
			if result.ReviewErrorCode == "" {
				result.ReviewErrorCode = "workflow_review_required"
			}
			if result.ReviewMessage == "" {
				result.ReviewMessage = "此节点需要人工检查后才能继续"
			}
			if err := p.store.FinishOperation(operation.ID, "needs_review", result.ReviewErrorCode, result.ReviewMessage, result.JSON); err != nil {
				return err
			}
			return p.pauseForReview(item, step.ID, operation.ID, result.ReviewMessage)
		}
		if result.ReviewMessage != "" {
			if err := p.store.FinishOperation(operation.ID, "needs_review", result.ReviewErrorCode, result.ReviewMessage, result.JSON); err != nil {
				return err
			}
			return p.pauseForReview(item, step.ID, operation.ID, result.ReviewMessage)
		}
		operation.Result = result.JSON
		if err := absorbResult(step.Kind, operation, &state); err != nil {
			if finishErr := p.store.FinishOperation(operation.ID, "needs_review", "workflow_result_invalid", err.Error(), result.JSON); finishErr != nil {
				return finishErr
			}
			return p.pauseForReview(item, step.ID, operation.ID, err.Error())
		}
		if err := p.store.FinishOperation(operation.ID, "succeeded", "", "", result.JSON); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return p.failCandidate(item, step.ID, operation.ID, fmt.Errorf("保存 %s 操作结果失败: %w", step.Kind, err))
		}
		if err := p.store.UpdateWorkflowCandidate(item.ID, "running", step.ID, operation.ID, ""); err != nil {
			return err
		}
		item.OperationID = operation.ID
		item.CurrentStep = step.ID
	}

	return p.store.UpdateWorkflowCandidate(item.ID, "succeeded", lastStepID(workflow), lastOperationID, "")
}

func (p *Processor) lockCandidate(ctx context.Context, id string) (func(), error) {
	p.locksMu.Lock()
	if p.locks == nil {
		p.locks = make(map[string]*candidateLock)
	}
	lock := p.locks[id]
	if lock == nil {
		lock = &candidateLock{semaphore: make(chan struct{}, 1)}
		p.locks[id] = lock
	}
	lock.refs++
	p.locksMu.Unlock()

	select {
	case lock.semaphore <- struct{}{}:
		return func() {
			<-lock.semaphore
			p.releaseCandidateLock(id, lock)
		}, nil
	case <-ctx.Done():
		p.releaseCandidateLock(id, lock)
		return nil, ctx.Err()
	}
}

func (p *Processor) releaseCandidateLock(id string, lock *candidateLock) {
	p.locksMu.Lock()
	defer p.locksMu.Unlock()
	lock.refs--
	if lock.refs == 0 && p.locks[id] == lock {
		delete(p.locks, id)
	}
}

func (p *Processor) pauseForConfirmation(item store.WorkflowCandidate, stepID, operationID string) error {
	return p.store.UpdateWorkflowCandidate(item.ID, "needs_confirmation", stepID, operationID, "")
}

func (p *Processor) pauseForReview(item store.WorkflowCandidate, stepID, operationID, message string) error {
	if len(message) > 2000 {
		message = message[:2000]
	}
	return p.store.UpdateWorkflowCandidate(item.ID, "needs_review", stepID, operationID, message)
}

func (p *Processor) failCandidate(item store.WorkflowCandidate, stepID, operationID string, cause error) error {
	if cause == nil {
		cause = errors.New("workflow node failed")
	}
	message := cause.Error()
	if len(message) > 2000 {
		message = message[:2000]
	}
	if err := p.store.UpdateWorkflowCandidate(item.ID, "failed", stepID, operationID, message); err != nil {
		return errors.Join(cause, err)
	}
	return cause
}

func supportedStep(kind string) bool {
	switch kind {
	case "metadata.lookup", "files.preview", "files.apply", "subtitles.search", "notion.upsert", "media_server.refresh", "javdb.remove_from_list", "javdb.add_to_list", "javlibrary.mark_owned", "release_list.add", "release_list.remove":
		return true
	default:
		return false
	}
}

func operationIdempotencyKey(workflow store.Workflow, run store.WorkflowRun, item store.WorkflowCandidate, step store.WorkflowStep, attempt int) string {
	value := fmt.Sprintf("%s\x00%d\x00%s\x00%s\x00%s\x00%d", workflow.ID, run.WorkflowVersion, run.ID, item.ID, step.ID, attempt)
	sum := sha256.Sum256([]byte(value))
	return "workflow-step:" + hex.EncodeToString(sum[:])
}

func firstStepID(workflow store.Workflow) string {
	if len(workflow.Steps) == 0 {
		return ""
	}
	return workflow.Steps[0].ID
}

func lastStepID(workflow store.Workflow) string {
	if len(workflow.Steps) == 0 {
		return ""
	}
	return workflow.Steps[len(workflow.Steps)-1].ID
}

func absorbResult(kind string, operation domain.Operation, state *nodeContext) error {
	switch kind {
	case "metadata.lookup":
		var result metadata.Result
		if err := json.Unmarshal(operation.Result, &result); err != nil {
			return fmt.Errorf("元数据操作结果无法读取: %w", err)
		}
		if result.IdentityOnly {
			if metadata.NormalizeNumber(result.Metadata.Number) != state.Identity {
				return errors.New("仅按番号继续的元数据结果与当前候选不匹配")
			}
			state.Metadata = nil
			state.IdentityOnly = true
			return nil
		}
		if result.NeedsReview {
			return errors.New("元数据结果标记为待人工检查")
		}
		if metadata.NormalizeNumber(result.Metadata.Number) != state.Identity || strings.TrimSpace(result.Metadata.Title) == "" {
			return errors.New("元数据编号或标题缺失/不匹配，需要人工检查")
		}
		state.Metadata = &result
		state.IdentityOnly = false
	case "files.preview":
		var plan files.Plan
		if err := json.Unmarshal(operation.Result, &plan); err != nil {
			return fmt.Errorf("文件整理预览结果无法读取: %w", err)
		}
		var input folderPreviewOperationInput
		if err := json.Unmarshal(operation.Input, &input); err != nil {
			return fmt.Errorf("文件整理预览输入无法读取: %w", err)
		}
		if plan.Version == "" {
			return errors.New("文件整理预览缺少计划版本，需要重新预览")
		}
		if metadata.NormalizeNumber(input.Request.Identity) != state.Identity || filepath.ToSlash(input.Request.SourcePath) != filepath.ToSlash(state.Candidate.SourcePath) {
			return errors.New("文件整理预览的作品编号或来源路径与候选文件不匹配")
		}
		if metadata.NormalizeNumber(input.Metadata.Number) != state.Identity || strings.TrimSpace(input.Metadata.Title) == "" || input.Request.MetadataDigest != files.MetadataDigest(input.Metadata) {
			return errors.New("文件整理预览元数据无效或与预览摘要不匹配")
		}
		if input.IdentityOnly != state.IdentityOnly {
			return errors.New("文件整理预览的资料核对方式与当前候选不一致")
		}
		if state.IdentityOnly && (input.Metadata.Title != state.Identity || len(input.Metadata.Actors) > 0 || input.Metadata.Maker != "" || input.Metadata.ReleaseDate != "") {
			return errors.New("仅按番号整理的预览包含未核对的元数据")
		}
		if !state.IdentityOnly && state.Metadata != nil && files.MetadataDigest(input.Metadata) != files.MetadataDigest(state.Metadata.Metadata) {
			return errors.New("文件整理预览使用的元数据与已确认的元数据步骤不一致")
		}
		if len(plan.Blockers) > 0 {
			return errors.New("文件整理预览包含阻断项，需要人工处理")
		}
		state.Preview = &previewState{OperationID: operation.ID, Request: input.Request, Metadata: input.Metadata, Plan: plan, IdentityOnly: input.IdentityOnly}
	case "files.apply":
		var receipt files.Receipt
		if err := json.Unmarshal(operation.Result, &receipt); err != nil || receipt.TaskID != operation.ID || receipt.PlanVersion == "" {
			return errors.New("文件移动回执无法核对，需要人工检查来源和目标目录")
		}
		state.Receipt = &receipt
	case "subtitles.search":
		var result subtitleSearchOperationResult
		if err := json.Unmarshal(operation.Result, &result); err != nil || metadata.NormalizeNumber(result.Number) != state.Identity || (result.Root != "import" && result.Root != "library") || result.VideoPath == "" || len(result.Items) > 40 {
			return errors.New("字幕搜索结果无法与当前作品核对")
		}
		if result.Skipped && strings.TrimSpace(result.SkipReason) == "" {
			return errors.New("字幕搜索虽然跳过，但没有说明匹配的规则")
		}
	case "notion.upsert":
		var result struct {
			PageID string `json:"page_id"`
		}
		if err := json.Unmarshal(operation.Result, &result); err != nil || strings.TrimSpace(result.PageID) == "" {
			return errors.New("Notion 未返回可核对的页面编号，需要按作品编号查询确认")
		}
	case "media_server.refresh":
		var result struct {
			Verified int `json:"verified"`
		}
		if err := json.Unmarshal(operation.Result, &result); err != nil || result.Verified < 1 {
			return errors.New("媒体服务器未确认任何精确媒体路径入库结果")
		}
	case "javdb.remove_from_list":
		var result javdbRemovalOperationResult
		if err := json.Unmarshal(operation.Result, &result); err != nil || result.VideoID == "" || result.ListID == "" || result.Outcome != string(javdb.RemoveRemoved) && result.Outcome != string(javdb.RemoveAlreadyAbsent) && result.Outcome != string(javdb.RemoveListNotFound) && result.Outcome != "reconciled_absent" {
			return errors.New("JavDB 未返回可核对的清单移除结果")
		}
	case "javdb.add_to_list":
		var result struct {
			Number  string           `json:"number"`
			ListID  string           `json:"list_id"`
			Outcome javdb.AddOutcome `json:"outcome"`
		}
		if err := json.Unmarshal(operation.Result, &result); err != nil || metadata.NormalizeNumber(result.Number) != state.Identity || result.ListID == "" || (result.Outcome != javdb.AddAdded && result.Outcome != javdb.AddAlreadyAdded) {
			return errors.New("JavDB 未返回可核对的清单加入结果")
		}
	case "release_list.add":
		var result struct {
			ReleaseItemID string `json:"release_item_id"`
			ListID        string `json:"list_id"`
			Added         bool   `json:"added"`
		}
		if err := json.Unmarshal(operation.Result, &result); err != nil || result.ReleaseItemID != state.Source.ReleaseItemID || result.ListID == "" || !result.Added {
			return errors.New("AVDA 清单没有返回可核对的加入结果")
		}
	case "javlibrary.mark_owned":
		var result struct {
			Number string `json:"number"`
			Marked bool   `json:"marked"`
		}
		if err := json.Unmarshal(operation.Result, &result); err != nil || metadata.NormalizeNumber(result.Number) != state.Identity || !result.Marked {
			return errors.New("JavLibrary 没有返回可核对的收藏结果")
		}
	}
	return nil
}

// serviceExecutor connects workflow nodes to the existing metadata, file and
// Notion services while keeping each action's persisted input explicit.
type serviceExecutor struct {
	store             candidateStore
	coordinator       metadata.Coordinator
	fileConfig        files.Config
	notionClient      notionWorkflowClient
	mediaServer       mediaserver.FileIndexer
	javdbManager      *javdb.SessionManager
	javlibraryManager *javlibrary.Manager
	subtitles         subtitlecat.Provider
}

func (e serviceExecutor) activeFileConfig(run store.WorkflowRun) files.Config {
	cfg := e.fileConfig
	directories := run.DirectoryConfig
	if !directories.Configured {
		if persisted, ok := e.store.(interface {
			DirectoryConfig() (domain.DirectoryConfig, error)
		}); ok {
			if value, err := persisted.DirectoryConfig(); err == nil && value.Configured {
				directories = value
			}
		}
		if !directories.Configured {
			if active, ok := e.store.(interface{ ActiveDirectoryConfig() domain.DirectoryConfig }); ok {
				directories = active.ActiveDirectoryConfig()
			}
		}
	}
	if directories.Configured {
		directories = domain.NormalizeDirectoryConfig(directories)
		cfg.ImportRoot, cfg.ImportRoots, cfg.LibraryRoot = directories.ImportRoot, append([]string(nil), directories.ImportRoots...), directories.LibraryRoot
	}
	if settings := e.runtimeSettings(); settings.Configured {
		if value, err := strconv.ParseUint(settings.FileMode, 8, 12); err == nil && value > 0 && value <= 0777 {
			cfg.FileMode = fs.FileMode(value)
		}
		if value, err := strconv.ParseUint(settings.DirectoryMode, 8, 12); err == nil && value > 0 && value <= 0777 {
			cfg.DirMode = fs.FileMode(value)
		}
		cfg.UID, cfg.GID = settings.UID, settings.GID
	}
	return cfg
}

func (e serviceExecutor) runtimeSettings() domain.RuntimeSettings {
	if e.store != nil {
		if settings, err := e.store.Settings(); err == nil && settings.Runtime.Configured {
			return settings.Runtime
		}
	}
	fileMode, directoryMode := e.fileConfig.FileMode, e.fileConfig.DirMode
	if fileMode == 0 {
		fileMode = 0644
	}
	if directoryMode == 0 {
		directoryMode = 0755
	}
	return domain.RuntimeSettings{
		Configured:    true,
		FileMode:      fmt.Sprintf("%04o", fileMode),
		DirectoryMode: fmt.Sprintf("%04o", directoryMode),
		UID:           e.fileConfig.UID,
		GID:           e.fileConfig.GID,
	}
}

func (e serviceExecutor) Prepare(_ context.Context, step store.WorkflowStep, in nodeContext) (json.RawMessage, string, error) {
	switch step.Kind {
	case "metadata.lookup":
		config, err := parseMetadataConfig(step.Config)
		if err != nil {
			return nil, "", err
		}
		if config.DataPolicy == "skip" {
			input := metadataOperationInput{Number: in.Identity, SkipLookup: true}
			encoded, err := json.Marshal(input)
			return encoded, "", err
		}
		adapters := config.Adapters
		if len(adapters) == 0 {
			for _, id := range in.Settings.EnabledAdapters {
				id = currentAdapterID(id)
				adapters = append(adapters, metadata.AdapterSelection{Adapter: id})
			}
			adapters = e.coordinator.PreferredSelection(adapters)
		}
		input := metadataOperationInput{
			Number: in.Identity, Overrides: mergeMetadataOverrides(config.Overrides, in.Candidate.Overrides),
			RequireReviewOnDifference: config.RequireReviewOnDifference,
			AcceptReview:              in.Candidate.ReviewAcceptedStep == step.ID,
		}
		for _, adapter := range adapters {
			input.Adapters = append(input.Adapters, adapter.Adapter)
		}
		input.Selection = adapters
		encoded, err := json.Marshal(input)
		return encoded, "", err
	case "files.preview":
		if in.Metadata == nil && !in.IdentityOnly {
			return nil, "files.preview requires a successful metadata.lookup step", nil
		}
		config, err := parseFileConfig(step.Config)
		if err != nil {
			return nil, "", err
		}
		layout := config.DirectoryLayout
		if layout == "" {
			layout = in.Settings.DirectoryLayout
		}
		if layout == "" {
			layout = "identity"
		}
		policy := config.MultiActorPolicy
		if policy == "" {
			policy = in.Settings.Processing.MultiActorPolicy
			if policy == "" {
				policy = "separate"
			}
		}
		media := metadata.Metadata{Number: in.Identity, Title: in.Identity}
		if in.Metadata != nil {
			media = in.Metadata.Metadata
		}
		request := files.Request{
			SourceRoot: workflowImportRootKey(in.Candidate.SourceRootID), SourcePath: filepath.FromSlash(in.Candidate.SourcePath), Identity: in.Identity,
			Actors: append([]string(nil), media.Actors...),
			Title:  media.Title, Maker: media.Maker, ReleaseDate: media.ReleaseDate,
			DirectoryLayout: layout, MultiActorPolicy: policy,
			MetadataDigest: files.MetadataDigest(media),
		}
		request.ActorDirectoryCandidates = metadataActorDirectoryCandidates(in.Metadata)
		files.ApplyProcessingSettings(&request, in.Settings.Processing)
		request.MultiActorPolicy = policy
		request.TransferMode = config.TransferMode
		if request.TransferMode == "" {
			request.TransferMode = "move"
		}
		if config.ConflictPolicy != "" {
			request.ConflictPolicy = config.ConflictPolicy
		}
		input := folderPreviewOperationInput{Request: request, Metadata: media, IdentityOnly: in.IdentityOnly}
		encoded, err := json.Marshal(input)
		return encoded, "", err
	case "files.apply":
		if in.Preview == nil {
			return nil, "files.apply requires a successful files.preview step", nil
		}
		input := fileApplyOperationInput{
			PreviewOperationID: in.Preview.OperationID,
			Request:            in.Preview.Request, Metadata: in.Preview.Metadata, Plan: in.Preview.Plan,
		}
		encoded, err := json.Marshal(input)
		return encoded, "", err
	case "subtitles.search":
		config, err := parseSubtitleSearchConfig(step.Config)
		if err != nil {
			return nil, "", err
		}
		root, videoPath := workflowImportRootKey(in.Candidate.SourceRootID), filepath.ToSlash(in.Candidate.SourcePath)
		if in.Receipt != nil {
			paths, pathErr := receiptVideoRelativePaths(*in.Receipt)
			if pathErr != nil || len(paths) != 1 {
				return nil, "字幕搜索位于文件整理之后，但无法从整理回执中确定唯一视频路径", nil
			}
			root, videoPath = "library", paths[0]
		}
		if err := files.ValidateVideoPath(e.activeFileConfig(in.Run), root, filepath.FromSlash(videoPath)); err != nil {
			return nil, "字幕搜索视频路径当前不可用，请检查文件整理结果或导入目录", nil
		}
		input := subtitleSearchOperationInput{Number: in.Identity, Root: root, VideoPath: filepath.ToSlash(videoPath)}
		if marker, matched := matchingSubtitleSkipMarker(filepath.Base(in.Candidate.SourcePath), config.SkipMarkers); matched {
			input.SkipReason = fmt.Sprintf("文件名包含字幕跳过标记 %q", marker)
		}
		encoded, err := json.Marshal(input)
		return encoded, "", err
	case "notion.upsert":
		if in.Metadata == nil {
			return nil, "notion.upsert requires a successful metadata.lookup step", nil
		}
		config, err := parseNotionConfig(step.Config)
		if err != nil {
			return nil, "", err
		}
		// A confirm-mode node is itself explicit authorization to create when no
		// exact-number page exists. Automatic creation requires a config flag.
		input := notionOperationInput{Number: in.Identity, AllowCreate: config.AllowCreate || step.Mode == "confirm"}
		title := in.Metadata.Metadata.Title
		input.Title = &title
		actors := append([]string(nil), in.Metadata.Metadata.Actors...)
		input.Actors = &actors
		if strings.TrimSpace(in.Metadata.Metadata.ReleaseDate) != "" {
			releaseDate, err := normalizeNotionReleaseDate(in.Metadata.Metadata.ReleaseDate)
			if err != nil {
				return nil, "", err
			}
			input.Date = &notion.DateRange{Start: releaseDate}
		}
		if config.URL != "" {
			if !safeWebURL(config.URL) {
				return nil, "", errors.New("Notion URL 必须是没有凭据的 http/https 地址")
			}
			input.URL = &config.URL
		} else {
			// Metadata URLs are kept in provenance rather than the normalized
			// metadata record. Prefer the number source, then the title source.
			sourceURL := in.Metadata.Provenance["number"].URL
			if sourceURL == "" {
				sourceURL = in.Metadata.Provenance["title"].URL
			}
			if sourceURL != "" {
				if !safeWebURL(sourceURL) {
					return nil, "Notion URL 来源无效，需要人工检查元数据来源", nil
				}
				input.URL = &sourceURL
			}
		}
		encoded, err := json.Marshal(input)
		return encoded, "", err
	case "media_server.refresh":
		if in.Receipt == nil {
			return nil, "media_server.refresh requires a successful files.apply step", nil
		}
		paths, err := receiptVideoPaths(e.activeFileConfig(in.Run).LibraryRoot, *in.Receipt)
		if err != nil {
			return nil, "文件整理回执中的视频路径无法安全核对，需要人工检查", nil
		}
		if len(paths) == 0 {
			return nil, "文件整理回执中没有可通知媒体服务器的视频文件", nil
		}
		encoded, err := json.Marshal(mediaServerRefreshOperationInput{Paths: paths})
		return encoded, "", err
	case "javdb.remove_from_list":
		config, err := parseJavDBRemovalConfig(step.Config)
		if err != nil {
			return nil, "", err
		}
		if !validJavDBListID(config.ListID) {
			return nil, "JavDB 清单 ID 无效，请在步骤配置中修正", nil
		}
		encoded, err := json.Marshal(javdbRemovalOperationInput{Number: in.Identity, ListID: config.ListID})
		return encoded, "", err
	case "javdb.add_to_list":
		config, err := parseJavDBRemovalConfig(step.Config)
		if err != nil {
			return nil, "", err
		}
		if !validJavDBListID(config.ListID) {
			return nil, "JavDB 清单 ID 无效，请在步骤配置中修正", nil
		}
		encoded, err := json.Marshal(map[string]string{"number": in.Identity, "list_id": config.ListID, "release_item_id": in.Source.ReleaseItemID})
		return encoded, "", err
	case "release_list.add":
		if in.Source.ReleaseItemID == "" {
			return nil, "此节点只能用于追更中心发现的作品", nil
		}
		listID := strings.TrimSpace(configString(step.Config, "list_id"))
		if listID == "" {
			return nil, "请为 AVDA 清单步骤选择目标清单", nil
		}
		encoded, err := json.Marshal(map[string]string{"release_item_id": in.Source.ReleaseItemID, "list_id": listID})
		return encoded, "", err
	case "release_list.remove":
		if in.Source.ReleaseItemID == "" {
			return nil, "此节点只能用于追更中心发现的作品", nil
		}
		listID := strings.TrimSpace(configString(step.Config, "list_id"))
		if listID == "" {
			return nil, "请为 AVDA 清单移除步骤选择目标清单", nil
		}
		encoded, err := json.Marshal(map[string]string{"release_item_id": in.Source.ReleaseItemID, "list_id": listID})
		return encoded, "", err
	case "javlibrary.mark_owned":
		encoded, err := json.Marshal(map[string]string{"number": in.Identity})
		return encoded, "", err
	default:
		return nil, "", fmt.Errorf("unsupported workflow node %q", step.Kind)
	}
}

func normalizeNotionReleaseDate(value string) (string, error) {
	value = strings.TrimSpace(value)
	if _, err := time.Parse("2006-01-02", value); err == nil {
		return value, nil
	}
	timestamp, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		return "", fmt.Errorf("元数据发布日期不是 YYYY-MM-DD 或 RFC3339 时间戳: %w", err)
	}
	return timestamp.Format("2006-01-02"), nil
}

func workflowImportRootKey(rootID string) string {
	if strings.TrimSpace(rootID) == "" {
		return "import"
	}
	return "import:" + rootID
}

func (e serviceExecutor) Execute(ctx context.Context, step store.WorkflowStep, operationID string, inputJSON json.RawMessage, in nodeContext) (executionResult, error) {
	switch step.Kind {
	case "metadata.lookup":
		var input metadataOperationInput
		if err := json.Unmarshal(inputJSON, &input); err != nil {
			return executionResult{}, err
		}
		config, configErr := parseMetadataConfig(step.Config)
		if configErr != nil {
			return executionResult{NeedsReview: true, ReviewErrorCode: "metadata_config_invalid", ReviewMessage: "元数据步骤配置需要人工检查"}, nil
		}
		if input.SkipLookup || config.DataPolicy == "skip" {
			encoded, err := json.Marshal(identityOnlyMetadata(in.Identity))
			return executionResult{JSON: encoded}, err
		}
		fallback := input.Selection
		if len(fallback) == 0 {
			fallback = make([]metadata.AdapterSelection, 0, len(input.Adapters))
			for _, adapter := range input.Adapters {
				fallback = append(fallback, metadata.AdapterSelection{Adapter: adapter})
			}
		}
		selection, reviewOnDifference, err := selectionFromConfig(step.Config, fallback)
		if err != nil {
			return executionResult{NeedsReview: true, ReviewErrorCode: "metadata_selection_invalid", ReviewMessage: "元数据来源配置需要人工检查：" + err.Error()}, nil
		}
		lookupCtx, cancel := context.WithTimeout(ctx, 40*time.Second)
		defer cancel()
		result, lookupErr := e.coordinator.Lookup(lookupCtx, metadata.MetadataQuery{MediaType: "jav", Number: input.Number}, metadata.Selection{
			Adapters: selection, Overrides: input.Overrides, Normalization: in.Settings.Processing.Normalization, RequireReviewOnDifference: reviewOnDifference,
		})
		if lookupCtx.Err() != nil && ctx.Err() != nil {
			return executionResult{}, errors.New("元数据查询超时或已取消")
		}
		if input.AcceptReview {
			accepted, acceptErr := applyAcceptedMetadata(result, input)
			if acceptErr == nil {
				encoded, marshalErr := json.Marshal(accepted)
				if marshalErr != nil {
					return executionResult{}, marshalErr
				}
				return executionResult{JSON: encoded}, nil
			}
		}
		resultJSON, marshalErr := json.Marshal(result)
		if marshalErr != nil {
			return executionResult{}, marshalErr
		}
		if lookupErr != nil {
			if lookupCtx.Err() != nil && ctx.Err() != nil {
				return executionResult{}, errors.New("元数据查询超时或已取消")
			}
			message := safeMetadataError(lookupErr)
			if lookupCtx.Err() != nil {
				message = "元数据查询超时，请人工核对编号和来源后再继续"
			}
			return executionResult{JSON: resultJSON, NeedsReview: true, ReviewErrorCode: "metadata_lookup_uncertain", ReviewMessage: message}, nil
		}
		if config.DataPolicy == "allow_empty" && metadataNotFound(result) {
			encoded, err := json.Marshal(identityOnlyMetadata(in.Identity))
			return executionResult{JSON: encoded}, err
		}
		if result.NeedsReview || metadata.NormalizeNumber(result.Metadata.Number) != in.Identity || strings.TrimSpace(result.Metadata.Title) == "" {
			return executionResult{JSON: resultJSON, NeedsReview: true, ReviewErrorCode: "metadata_review_required", ReviewMessage: metadataReviewMessage(result)}, nil
		}
		if config.Review {
			return executionResult{JSON: resultJSON, NeedsReview: true, ReviewErrorCode: "metadata_review_required", ReviewMessage: "此步骤配置要求人工检查元数据结果"}, nil
		}
		return executionResult{JSON: resultJSON}, nil

	case "files.preview":
		var input folderPreviewOperationInput
		if err := json.Unmarshal(inputJSON, &input); err != nil {
			return executionResult{}, err
		}
		previewCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		plan, err := files.BuildWithMetadata(previewCtx, e.activeFileConfig(in.Run), input.Request, input.Metadata)
		if err != nil {
			return executionResult{}, fmt.Errorf("文件整理预览失败: %w", err)
		}
		resultJSON, err := json.Marshal(plan)
		if err != nil {
			return executionResult{}, err
		}
		if len(plan.Blockers) > 0 {
			return executionResult{JSON: resultJSON, NeedsReview: true, ReviewErrorCode: "plan_blocked", ReviewMessage: "文件整理预览包含阻断项，请先处理来源或目标目录"}, nil
		}
		return executionResult{JSON: resultJSON}, nil

	case "files.apply":
		var input fileApplyOperationInput
		if err := json.Unmarshal(inputJSON, &input); err != nil || input.PreviewOperationID == "" || input.Plan.Version == "" {
			return executionResult{NeedsReview: true, ReviewErrorCode: "preview_required", ReviewMessage: "提交整理前需要一份有效且成功的预览"}, nil
		}
		if len(input.Plan.Blockers) > 0 {
			return executionResult{NeedsReview: true, ReviewErrorCode: "plan_blocked", ReviewMessage: "整理预览存在阻断项，不能提交"}, nil
		}
		if metadata.NormalizeNumber(input.Metadata.Number) != metadata.NormalizeNumber(input.Request.Identity) || strings.TrimSpace(input.Metadata.Title) == "" || input.Request.MetadataDigest != files.MetadataDigest(input.Metadata) {
			return executionResult{NeedsReview: true, ReviewErrorCode: "metadata_invalid", ReviewMessage: "提交计划的元数据与预览不匹配，需要重新检查"}, nil
		}
		applyCtx, cancel := context.WithTimeout(ctx, 12*time.Hour)
		defer cancel()
		progress := func(value files.Progress) error {
			snapshot, err := json.Marshal(domain.OperationProgress{
				Phase: value.Phase, CurrentFile: value.CurrentFile,
				BytesDone: value.BytesDone, BytesTotal: value.BytesTotal,
				UpdatedAt: time.Now().UTC().Format(time.RFC3339Nano),
			})
			if err != nil {
				return err
			}
			return e.store.UpdateOperationProgress(operationID, snapshot)
		}
		receipt, err := files.CommitWithProgress(applyCtx, e.activeFileConfig(in.Run), input.Request, input.Plan, operationID, input.Metadata, progress)
		if err != nil {
			if errors.Is(err, files.ErrStalePlan) || errors.Is(err, files.ErrBlockedPlan) || errors.Is(err, files.ErrTargetExists) {
				return executionResult{NeedsReview: true, ReviewErrorCode: "plan_reconfirmation_required", ReviewMessage: err.Error()}, nil
			}
			return executionResult{}, fmt.Errorf("移动文件失败: %w", err)
		}
		resultJSON, err := json.Marshal(receipt)
		return executionResult{JSON: resultJSON}, err

	case "subtitles.search":
		var input subtitleSearchOperationInput
		if err := json.Unmarshal(inputJSON, &input); err != nil || metadata.NormalizeNumber(input.Number) != in.Identity || (input.Root != "import" && input.Root != "library") || input.VideoPath == "" {
			return executionResult{NeedsReview: true, ReviewErrorCode: "subtitle_search_input_invalid", ReviewMessage: "字幕搜索的作品编号或视频路径无法核对"}, nil
		}
		if input.SkipReason != "" {
			resultJSON, err := json.Marshal(subtitleSearchOperationResult{
				Number: input.Number, Root: input.Root, VideoPath: input.VideoPath,
				Skipped: true, SkipReason: input.SkipReason,
				SearchResult: subtitlecat.SearchResult{Items: []subtitlecat.Candidate{}},
			})
			return executionResult{JSON: resultJSON}, err
		}
		if e.subtitles == nil {
			return executionResult{NeedsReview: true, ReviewErrorCode: "subtitle_provider_unavailable", ReviewMessage: "字幕来源当前不可用；请检查 SubtitleCat 服务后重试"}, nil
		}
		searchCtx, cancel := context.WithTimeout(ctx, 50*time.Second)
		defer cancel()
		found, err := e.subtitles.Search(searchCtx, input.Number)
		if err != nil {
			return executionResult{}, fmt.Errorf("搜索中文字幕失败: %w", err)
		}
		if found.Items == nil {
			found.Items = []subtitlecat.Candidate{}
		}
		resultJSON, err := json.Marshal(subtitleSearchOperationResult{
			Number: input.Number, Root: input.Root, VideoPath: input.VideoPath, SearchResult: found,
		})
		return executionResult{JSON: resultJSON}, err

	case "notion.upsert":
		var input notionOperationInput
		if err := json.Unmarshal(inputJSON, &input); err != nil {
			return executionResult{}, err
		}
		if e.notionClient == nil || !e.notionClient.Configured() {
			return executionResult{NeedsReview: true, ReviewErrorCode: "notion_not_configured", ReviewMessage: "Notion 未配置可写入的数据源，请先检查集成设置"}, nil
		}
		if !input.AllowCreate {
			return executionResult{NeedsReview: true, ReviewErrorCode: "notion_create_confirmation_required", ReviewMessage: "Notion upsert 需要在步骤配置中明确允许无匹配记录时创建"}, nil
		}
		record := notion.WritableRecord{Number: input.Number}
		if input.Title != nil {
			record.Title = notion.Field[string]{Set: true, Value: *input.Title}
		}
		if input.Actors != nil {
			record.Actors = notion.Field[[]string]{Set: true, Value: *input.Actors}
		}
		if input.Date != nil {
			record.Date = notion.Field[notion.DateRange]{Set: true, Value: *input.Date}
		}
		if input.URL != nil {
			record.URL = notion.Field[string]{Set: true, Value: *input.URL}
		}
		writeCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
		defer cancel()
		result, err := e.notionClient.UpsertByNumber(writeCtx, record)
		if err != nil {
			if errors.Is(err, notion.ErrCreateOutcomeUnknown) || errors.Is(err, notion.ErrDuplicateNumber) || errors.Is(err, notion.ErrArchivedRecord) {
				return executionResult{NeedsReview: true, ReviewErrorCode: "notion_reconciliation_required", ReviewMessage: "Notion 写入结果需要按作品编号核对，避免重复创建"}, nil
			}
			if writeCtx.Err() != nil {
				return executionResult{NeedsReview: true, ReviewErrorCode: "notion_reconciliation_required", ReviewMessage: "Notion 写入超时或已取消；请按作品编号核对写入结果后再恢复"}, nil
			}
			return executionResult{}, fmt.Errorf("Notion 写入失败: %w", err)
		}
		resultJSON, err := json.Marshal(map[string]any{"page_id": result.PageID, "created": result.Created})
		return executionResult{JSON: resultJSON}, err

	case "media_server.refresh":
		if e.mediaServer == nil || !e.mediaServer.Configured() {
			return executionResult{NeedsReview: true, ReviewErrorCode: "media_server_not_configured", ReviewMessage: "媒体服务器尚未配置可用连接，请先检查集成设置"}, nil
		}
		var input mediaServerRefreshOperationInput
		if err := json.Unmarshal(inputJSON, &input); err != nil || len(input.Paths) == 0 || len(input.Paths) > 50 {
			return executionResult{NeedsReview: true, ReviewErrorCode: "media_server_paths_invalid", ReviewMessage: "没有可核对的媒体服务器视频路径"}, nil
		}
		verifyCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
		defer cancel()
		verified := 0
		for _, mediaPath := range input.Paths {
			if !filepath.IsAbs(mediaPath) {
				return executionResult{NeedsReview: true, ReviewErrorCode: "media_server_paths_invalid", ReviewMessage: "媒体路径不是服务器本地绝对路径"}, nil
			}
			err := e.mediaServer.NotifyPathUpdated(verifyCtx, mediaPath, mediaserver.ChangeCreated)
			if err != nil {
				return executionResult{}, fmt.Errorf("媒体服务器路径通知失败: %w", err)
			}
			found := false
			for attempt := 0; attempt < 5; attempt++ {
				item, findErr := e.mediaServer.FindByPath(verifyCtx, mediaPath)
				if findErr != nil {
					if verifyCtx.Err() != nil {
						return executionResult{JSON: mustJSON(map[string]any{"verified": verified}), NeedsReview: true, ReviewErrorCode: "media_server_confirmation_required", ReviewMessage: "媒体服务器精确路径核对超时或失败；请检查媒体库路径映射和扫描状态后重试"}, nil
					}
					return executionResult{JSON: mustJSON(map[string]any{"verified": verified}), NeedsReview: true, ReviewErrorCode: "media_server_confirmation_required", ReviewMessage: "媒体服务器未能完成精确路径核对；请检查连接和媒体库状态"}, nil
				}
				if item != nil {
					if strings.TrimSpace(item.ID) == "" {
						return executionResult{JSON: mustJSON(map[string]any{"verified": verified}), NeedsReview: true, ReviewErrorCode: "media_server_confirmation_required", ReviewMessage: "媒体服务器返回的精确路径条目缺少 ID，需要人工检查"}, nil
					}
					verified++
					found = true
					break
				}
				if attempt < 4 {
					select {
					case <-verifyCtx.Done():
						return executionResult{JSON: mustJSON(map[string]any{"verified": verified}), NeedsReview: true, ReviewErrorCode: "media_server_confirmation_required", ReviewMessage: "媒体服务器尚未完成路径核对，请检查媒体库路径映射后重试"}, nil
					case <-time.After(2 * time.Second):
					}
				}
			}
			if !found {
				return executionResult{JSON: mustJSON(map[string]any{"verified": verified}), NeedsReview: true, ReviewErrorCode: "media_server_confirmation_required", ReviewMessage: "媒体服务器已接受路径通知，但没有找到完全相同路径的条目；请检查路径映射和扫描状态后重试"}, nil
			}
		}
		resultJSON, err := json.Marshal(map[string]any{"verified": verified})
		return executionResult{JSON: resultJSON}, err

	case "javdb.remove_from_list":
		if e.javdbManager == nil {
			return executionResult{NeedsReview: true, ReviewErrorCode: "javdb_not_configured", ReviewMessage: "JavDB 会话管理器不可用，请先检查集成设置"}, nil
		}
		var input javdbRemovalOperationInput
		if err := json.Unmarshal(inputJSON, &input); err != nil || metadata.NormalizeNumber(input.Number) != in.Identity || !validJavDBListID(input.ListID) {
			return executionResult{NeedsReview: true, ReviewErrorCode: "javdb_config_invalid", ReviewMessage: "JavDB 移除步骤配置无效"}, nil
		}
		searchCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		search := e.javdbManager.Search(searchCtx, input.Number)
		cancel()
		if search.Status != javdb.StatusAuthenticated {
			return executionResult{JSON: mustJSON(javdbRemovalOperationResult{Number: input.Number, ListID: input.ListID}), NeedsReview: true, ReviewErrorCode: "javdb_search_unavailable", ReviewMessage: "JavDB 未能提供已认证的作品搜索结果，未发送清单修改"}, nil
		}
		matches := make(map[string]javdb.SearchHit)
		for _, hit := range search.Items {
			if metadata.NormalizeNumber(hit.Number) == in.Identity && hit.VideoID != "" {
				matches[hit.VideoID] = hit
			}
		}
		if len(matches) != 1 {
			message := "JavDB 没有返回唯一的精确番号匹配，未发送清单修改"
			code := "javdb_exact_match_missing"
			if len(matches) > 1 {
				message, code = "JavDB 返回多个相同番号的作品，未发送清单修改", "javdb_exact_match_ambiguous"
			}
			return executionResult{JSON: mustJSON(javdbRemovalOperationResult{Number: input.Number, ListID: input.ListID}), NeedsReview: true, ReviewErrorCode: code, ReviewMessage: message}, nil
		}
		var hit javdb.SearchHit
		for _, exact := range matches {
			hit = exact
		}
		videoID, err := javdb.ParseVideoID(hit.VideoID)
		if err != nil {
			return executionResult{NeedsReview: true, ReviewErrorCode: "javdb_exact_match_invalid", ReviewMessage: "JavDB 返回的精确作品引用无效，未发送清单修改"}, nil
		}
		removeCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
		removal := e.javdbManager.RemoveFromList(removeCtx, videoID, input.ListID)
		cancel()
		resultJSON, err := json.Marshal(javdbRemovalOperationResult{
			Number: input.Number, VideoID: string(videoID), ListID: input.ListID,
			Outcome: string(removal.Outcome), Attempted: removal.Attempted,
		})
		if err != nil {
			return executionResult{}, err
		}
		switch removal.Outcome {
		case javdb.RemoveRemoved, javdb.RemoveAlreadyAbsent, javdb.RemoveListNotFound:
			if removal.Status != javdb.StatusAuthenticated {
				return executionResult{JSON: resultJSON, NeedsReview: true, ReviewErrorCode: "javdb_removal_uncertain", ReviewMessage: "JavDB 移除结果未能通过完整清单状态确认"}, nil
			}
			return executionResult{JSON: resultJSON}, nil

		case "javdb.add_to_list":
			if e.javdbManager == nil || !e.javdbManager.Status().Configured {
				return executionResult{NeedsReview: true, ReviewErrorCode: "javdb_not_configured", ReviewMessage: "JavDB 尚未登录；请先检查服务连接设置"}, nil
			}
			var input struct {
				Number        string `json:"number"`
				ListID        string `json:"list_id"`
				ReleaseItemID string `json:"release_item_id"`
			}
			if err := json.Unmarshal(inputJSON, &input); err != nil || metadata.NormalizeNumber(input.Number) != in.Identity || !validJavDBListID(input.ListID) {
				return executionResult{NeedsReview: true, ReviewErrorCode: "javdb_config_invalid", ReviewMessage: "JavDB 加入步骤配置无效"}, nil
			}
			searchCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
			page := e.javdbManager.Search(searchCtx, input.Number)
			cancel()
			if page.Status != javdb.StatusAuthenticated {
				return executionResult{JSON: mustJSON(map[string]any{"number": input.Number, "list_id": input.ListID, "outcome": javdb.AddNotAttempted, "status": page.Status}), NeedsReview: true, ReviewErrorCode: "javdb_search_unavailable", ReviewMessage: "JavDB 无法完成番号核对，没有发送清单修改"}, nil
			}
			var matches []javdb.SearchHit
			for _, hit := range page.Items {
				if metadata.NormalizeNumber(hit.Number) == in.Identity {
					matches = append(matches, hit)
				}
			}
			if len(matches) != 1 {
				code, message := "javdb_exact_match_missing", "JavDB 未返回唯一的精确番号匹配，没有发送清单修改"
				if len(matches) > 1 {
					code, message = "javdb_exact_match_ambiguous", "JavDB 返回多个相同番号的作品，没有发送清单修改"
				}
				return executionResult{JSON: mustJSON(map[string]any{"number": input.Number, "list_id": input.ListID, "outcome": javdb.AddNotAttempted, "matches": len(matches)}), NeedsReview: true, ReviewErrorCode: code, ReviewMessage: message}, nil
			}
			videoID, err := javdb.ParseVideoID(matches[0].VideoID)
			if err != nil {
				parsed, _, parseErr := javdb.ParseVideoDetailURL(matches[0].URL)
				if parseErr != nil {
					return executionResult{NeedsReview: true, ReviewErrorCode: "javdb_exact_match_invalid", ReviewMessage: "JavDB 作品引用无效，没有发送清单修改"}, nil
				}
				videoID = javdb.VideoID(parsed)
			}
			addCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
			result := e.javdbManager.AddToList(addCtx, videoID, input.ListID)
			cancel()
			payload := mustJSON(map[string]any{"number": input.Number, "list_id": input.ListID, "release_item_id": input.ReleaseItemID, "video_url": matches[0].URL, "outcome": result.Outcome, "attempted": result.Attempted, "status": result.Status})
			switch result.Outcome {
			case javdb.AddAdded, javdb.AddAlreadyAdded:
				return executionResult{JSON: payload}, nil
			case javdb.AddListNotFound:
				return executionResult{JSON: payload, NeedsReview: true, ReviewErrorCode: "javdb_list_not_found", ReviewMessage: "JavDB 没有找到指定清单；请刷新清单后再确认"}, nil
			case javdb.AddUncertain:
				return executionResult{JSON: payload, NeedsReview: true, ReviewErrorCode: "javdb_add_uncertain", ReviewMessage: "JavDB 加入结果无法确认；请先核对清单状态，不要直接重试"}, nil
			default:
				return executionResult{JSON: payload, NeedsReview: true, ReviewErrorCode: "javdb_add_not_attempted", ReviewMessage: "JavDB 未发送加入请求；请检查登录状态后再继续"}, nil
			}

		case "release_list.add":
			var input struct {
				ReleaseItemID string `json:"release_item_id"`
				ListID        string `json:"list_id"`
			}
			if err := json.Unmarshal(inputJSON, &input); err != nil || input.ReleaseItemID == "" || input.ReleaseItemID != in.Source.ReleaseItemID || input.ListID == "" {
				return executionResult{NeedsReview: true, ReviewErrorCode: "release_list_input_invalid", ReviewMessage: "AVDA 清单步骤配置无法核对"}, nil
			}
			listStore, ok := e.store.(interface{ AddReleaseItemToList(string, string) error })
			if !ok {
				return executionResult{}, errors.New("AVDA 清单服务不可用")
			}
			if err := listStore.AddReleaseItemToList(input.ListID, input.ReleaseItemID); err != nil {
				return executionResult{}, fmt.Errorf("加入 AVDA 清单失败: %w", err)
			}
			return executionResult{JSON: mustJSON(map[string]any{"release_item_id": input.ReleaseItemID, "list_id": input.ListID, "added": true})}, nil
		case "release_list.remove":
			var input struct {
				ReleaseItemID string `json:"release_item_id"`
				ListID        string `json:"list_id"`
			}
			if err := json.Unmarshal(inputJSON, &input); err != nil || input.ReleaseItemID == "" || input.ReleaseItemID != in.Source.ReleaseItemID || input.ListID == "" {
				return executionResult{NeedsReview: true, ReviewErrorCode: "release_list_input_invalid", ReviewMessage: "AVDA 清单移除步骤配置无法核对"}, nil
			}
			listStore, ok := e.store.(interface{ RemoveReleaseItemFromList(string, string) error })
			if !ok {
				return executionResult{}, errors.New("AVDA 清单服务不可用")
			}
			if err := listStore.RemoveReleaseItemFromList(input.ListID, input.ReleaseItemID); err != nil {
				return executionResult{}, fmt.Errorf("从 AVDA 清单移除失败: %w", err)
			}
			return executionResult{JSON: mustJSON(map[string]any{"release_item_id": input.ReleaseItemID, "list_id": input.ListID, "removed": true})}, nil
		case javdb.RemoveUncertain:
			return executionResult{JSON: resultJSON, NeedsReview: true, ReviewErrorCode: "javdb_removal_uncertain", ReviewMessage: "JavDB 移除请求可能已发出；请先核对清单状态，再决定是否重试"}, nil
		default:
			return executionResult{JSON: resultJSON, NeedsReview: true, ReviewErrorCode: "javdb_remove_not_attempted", ReviewMessage: "JavDB 未能确认清单状态，且未确认移除请求已发送；检查会话后可重试"}, nil
		}
	case "javlibrary.mark_owned":
		if e.javlibraryManager == nil || !e.javlibraryManager.Configured() {
			return executionResult{NeedsReview: true, ReviewErrorCode: "javlibrary_not_configured", ReviewMessage: "JavLibrary Cookie 未配置；请在服务连接设置中保存后重试，配置会立即生效"}, nil
		}
		var input struct {
			Number string `json:"number"`
		}
		if err := json.Unmarshal(inputJSON, &input); err != nil || metadata.NormalizeNumber(input.Number) != in.Identity {
			return executionResult{NeedsReview: true, ReviewErrorCode: "javlibrary_input_invalid", ReviewMessage: "JavLibrary 作品编号无法核对，未发送修改"}, nil
		}
		writeCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
		defer cancel()
		if err := e.javlibraryManager.SetOwned(writeCtx, input.Number); err != nil {
			return executionResult{NeedsReview: true, ReviewErrorCode: "javlibrary_result_uncertain", ReviewMessage: "JavLibrary 未返回可确认的收藏成功结果；请先检查作品的‘我拥有’状态，再手动恢复"}, nil
		}
		return executionResult{JSON: mustJSON(map[string]any{"number": input.Number, "marked": true})}, nil
	default:
		return executionResult{NeedsReview: true, ReviewErrorCode: "unsupported_step", ReviewMessage: "当前版本不支持此工作流节点"}, nil
	}
}

type metadataOperationInput struct {
	Number                    string                       `json:"number"`
	Adapters                  []string                     `json:"adapters"`
	Selection                 []metadata.AdapterSelection  `json:"selection,omitempty"`
	Overrides                 map[string]metadata.Override `json:"overrides,omitempty"`
	RequireReviewOnDifference bool                         `json:"require_review_on_difference,omitempty"`
	AcceptReview              bool                         `json:"accept_review,omitempty"`
	SkipLookup                bool                         `json:"skip_lookup,omitempty"`
}

// metadataActorDirectoryCandidates preserves competing first-actor spellings
// from metadata sources so the file planner can reuse a known directory name.
func metadataActorDirectoryCandidates(result *metadata.Result) []string {
	if result == nil {
		return nil
	}
	seen := make(map[string]bool)
	values := make([]string, 0, len(result.Differences["actors"])+1)
	appendActor := func(value string) {
		value = strings.TrimSpace(value)
		key := strings.ToLower(value)
		if value == "" || seen[key] {
			return
		}
		seen[key] = true
		values = append(values, value)
	}
	if len(result.Metadata.Actors) > 0 {
		appendActor(result.Metadata.Actors[0])
	}
	for _, alternative := range result.Differences["actors"] {
		switch actors := alternative.Value.(type) {
		case []string:
			if len(actors) > 0 {
				appendActor(actors[0])
			}
		case []any:
			for _, actor := range actors {
				if name, ok := actor.(string); ok && strings.TrimSpace(name) != "" {
					appendActor(name)
					break
				}
			}
		case string:
			appendActor(actors)
		}
	}
	return values
}

func mergeMetadataOverrides(configured, candidate map[string]metadata.Override) map[string]metadata.Override {
	merged := make(map[string]metadata.Override, len(configured)+len(candidate))
	for field, override := range configured {
		merged[field] = override
	}
	for field, override := range candidate {
		merged[field] = override
	}
	return merged
}

func applyAcceptedMetadata(result metadata.Result, input metadataOperationInput) (metadata.Result, error) {
	if result.Provenance == nil {
		result.Provenance = make(map[string]metadata.Source)
	}
	titleOverride, exists := input.Overrides["title"]
	if !exists {
		return result, errors.New("manual title is required to accept a metadata result")
	}
	titleJSON, err := json.Marshal(titleOverride.Value)
	if err != nil {
		return result, err
	}
	var title string
	if err = json.Unmarshal(titleJSON, &title); err != nil || strings.TrimSpace(title) == "" {
		return result, errors.New("manual title is invalid")
	}
	result.Metadata.Number = input.Number
	result.Metadata.Title = strings.TrimSpace(title)
	if override, ok := input.Overrides["actors"]; ok {
		actorsJSON, marshalErr := json.Marshal(override.Value)
		if marshalErr != nil {
			return result, marshalErr
		}
		var actors []string
		if unmarshalErr := json.Unmarshal(actorsJSON, &actors); unmarshalErr != nil {
			return result, errors.New("manual actors are invalid")
		}
		result.Metadata.Actors = actors
		result.Provenance["actors"] = metadata.Source{Manual: true, Locked: override.Locked}
	}
	result.Provenance["number"] = metadata.Source{Manual: true, Locked: true}
	result.Provenance["title"] = metadata.Source{Manual: true, Locked: titleOverride.Locked}
	result.NeedsReview = false
	result.Warnings = append(result.Warnings, "用户已人工核对并接受编号与标题")
	return result, nil
}

type folderPreviewOperationInput struct {
	files.Request
	Metadata     metadata.Metadata `json:"metadata"`
	IdentityOnly bool              `json:"identity_only,omitempty"`
}

type fileApplyOperationInput struct {
	PreviewOperationID string            `json:"preview_operation_id"`
	Request            files.Request     `json:"request"`
	Metadata           metadata.Metadata `json:"metadata"`
	Plan               files.Plan        `json:"plan"`
}

type notionOperationInput struct {
	Number      string            `json:"number"`
	Title       *string           `json:"title,omitempty"`
	Actors      *[]string         `json:"actors,omitempty"`
	Date        *notion.DateRange `json:"date,omitempty"`
	URL         *string           `json:"url,omitempty"`
	AllowCreate bool              `json:"allow_create"`
}

type mediaServerRefreshOperationInput struct {
	Paths []string `json:"paths"`
}

type javdbRemovalOperationInput struct {
	Number string `json:"number"`
	ListID string `json:"list_id"`
}

type javdbRemovalOperationResult struct {
	Number    string `json:"number"`
	VideoID   string `json:"video_id,omitempty"`
	ListID    string `json:"list_id"`
	Outcome   string `json:"outcome,omitempty"`
	Attempted bool   `json:"attempted"`
}

type javdbRemovalNodeConfig struct {
	ListID string `json:"list_id"`
}

type subtitleSearchNodeConfig struct {
	SkipMarkers []string `json:"skip_markers"`
}

type metadataNodeConfig struct {
	Adapters                  []metadata.AdapterSelection  `json:"-"`
	Overrides                 map[string]metadata.Override `json:"overrides,omitempty"`
	RequireReviewOnDifference bool                         `json:"require_review_on_difference,omitempty"`
	Review                    bool                         `json:"review,omitempty"`
	DataPolicy                string                       `json:"data_policy,omitempty"`
}

type fileNodeConfig struct {
	DirectoryLayout  string `json:"directory_layout,omitempty"`
	MultiActorPolicy string `json:"multi_actor_policy,omitempty"`
	ConflictPolicy   string `json:"conflict_policy,omitempty"`
	TransferMode     string `json:"transfer_mode,omitempty"`
}

type notionNodeConfig struct {
	AllowCreate bool   `json:"allow_create,omitempty"`
	URL         string `json:"url,omitempty"`
}

func parseMetadataConfig(raw json.RawMessage) (metadataNodeConfig, error) {
	if len(raw) == 0 {
		raw = json.RawMessage(`{}`)
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(raw, &object); err != nil || object == nil {
		return metadataNodeConfig{}, errors.New("元数据步骤配置必须是 JSON 对象")
	}
	var config metadataNodeConfig
	if value := object["overrides"]; len(value) > 0 {
		if err := json.Unmarshal(value, &config.Overrides); err != nil {
			return config, errors.New("overrides 配置无效")
		}
	}
	if value := object["require_review_on_difference"]; len(value) > 0 {
		if err := json.Unmarshal(value, &config.RequireReviewOnDifference); err != nil {
			return config, errors.New("require_review_on_difference 配置无效")
		}
	}
	if value := object["review"]; len(value) > 0 {
		if err := json.Unmarshal(value, &config.Review); err != nil {
			return config, errors.New("review 配置无效")
		}
	}
	if value := object["data_policy"]; len(value) > 0 {
		if err := json.Unmarshal(value, &config.DataPolicy); err != nil {
			return config, errors.New("data_policy 配置无效")
		}
	}
	if config.DataPolicy == "" {
		config.DataPolicy = "required"
	}
	if config.DataPolicy != "required" && config.DataPolicy != "allow_empty" && config.DataPolicy != "skip" {
		return config, errors.New("data_policy 只能是 required、allow_empty 或 skip")
	}
	if value := object["adapters"]; len(value) > 0 && string(value) != "null" {
		var rawItems []json.RawMessage
		if err := json.Unmarshal(value, &rawItems); err != nil {
			return config, errors.New("adapters 必须是字符串或对象数组")
		}
		for _, rawItem := range rawItems {
			var id string
			if err := json.Unmarshal(rawItem, &id); err == nil {
				config.Adapters = append(config.Adapters, metadata.AdapterSelection{Adapter: currentAdapterID(strings.TrimSpace(id))})
				continue
			}
			var selection metadata.AdapterSelection
			if err := json.Unmarshal(rawItem, &selection); err != nil || strings.TrimSpace(selection.Adapter) == "" {
				return config, errors.New("adapter 对象需要 adapter 字段")
			}
			selection.Adapter = currentAdapterID(strings.TrimSpace(selection.Adapter))
			config.Adapters = append(config.Adapters, selection)
		}
	}
	return config, nil
}

func identityOnlyMetadata(number string) metadata.Result {
	number = metadata.NormalizeNumber(number)
	return metadata.Result{
		Metadata:     metadata.Metadata{Number: number, Title: number},
		IdentityOnly: true,
		Provenance:   map[string]metadata.Source{},
		Differences:  map[string][]metadata.FieldAlternative{},
		Outcomes:     []metadata.Outcome{},
		Warnings:     []string{"未使用作品资料；整理计划仅按标准化番号生成。"},
	}
}

func metadataNotFound(result metadata.Result) bool {
	if len(result.Outcomes) == 0 || strings.TrimSpace(result.Metadata.Number) != "" || strings.TrimSpace(result.Metadata.Title) != "" {
		return false
	}
	for _, outcome := range result.Outcomes {
		if len(outcome.Candidates) != 0 {
			return false
		}
		if outcome.Error != nil && outcome.Error.Kind != metadata.NotFound {
			return false
		}
	}
	return true
}

func selectionFromConfig(raw json.RawMessage, fallback []metadata.AdapterSelection) ([]metadata.AdapterSelection, bool, error) {
	config, err := parseMetadataConfig(raw)
	if err != nil {
		return nil, false, err
	}
	selection := config.Adapters
	if len(selection) == 0 {
		selection = append(selection, fallback...)
	}
	if len(selection) < 1 || len(selection) > 4 {
		return nil, false, errors.New("请配置一到四个元数据来源")
	}
	seen := map[string]bool{}
	for _, item := range selection {
		if item.Adapter != "metatube" && item.Adapter != "r18dev" && item.Adapter != "javdb" && item.Adapter != "dmm" || seen[item.Adapter] {
			return nil, false, errors.New("元数据服务无效或重复")
		}
		seen[item.Adapter] = true
	}
	return selection, config.RequireReviewOnDifference, nil
}

func currentAdapterID(id string) string {
	if id == "javinizer" {
		return "r18dev"
	}
	return id
}

func parseFileConfig(raw json.RawMessage) (fileNodeConfig, error) {
	var config fileNodeConfig
	if len(raw) == 0 {
		return config, nil
	}
	if err := json.Unmarshal(raw, &config); err != nil {
		return config, errors.New("文件整理步骤配置无效")
	}
	if config.DirectoryLayout != "" && config.DirectoryLayout != "identity" && config.DirectoryLayout != "actor" {
		return config, errors.New("directory_layout 只支持 identity 或 actor")
	}
	if config.MultiActorPolicy != "" && config.MultiActorPolicy != "separate" && config.MultiActorPolicy != "first" {
		return config, errors.New("multi_actor_policy 只支持 separate 或 first")
	}
	if config.ConflictPolicy != "" && config.ConflictPolicy != "skip" && config.ConflictPolicy != "overwrite" {
		return config, errors.New("conflict_policy 只支持 skip 或 overwrite")
	}
	if config.TransferMode != "" && config.TransferMode != "move" && config.TransferMode != "copy" && config.TransferMode != "direct_move" {
		return config, errors.New("transfer_mode 只支持 move、copy 或 direct_move")
	}
	return config, nil
}

func parseNotionConfig(raw json.RawMessage) (notionNodeConfig, error) {
	var config notionNodeConfig
	if len(raw) == 0 {
		return config, nil
	}
	if err := json.Unmarshal(raw, &config); err != nil {
		return config, errors.New("Notion 步骤配置无效")
	}
	config.URL = strings.TrimSpace(config.URL)
	return config, nil
}

func parseJavDBRemovalConfig(raw json.RawMessage) (javdbRemovalNodeConfig, error) {
	var config javdbRemovalNodeConfig
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &config); err != nil {
			return config, errors.New("JavDB 移除步骤配置无效")
		}
	}
	config.ListID = strings.TrimSpace(config.ListID)
	return config, nil
}

func configString(raw json.RawMessage, key string) string {
	var config map[string]json.RawMessage
	if len(raw) == 0 || json.Unmarshal(raw, &config) != nil {
		return ""
	}
	var value string
	_ = json.Unmarshal(config[key], &value)
	return value
}

func parseSubtitleSearchConfig(raw json.RawMessage) (subtitleSearchNodeConfig, error) {
	var config subtitleSearchNodeConfig
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &config); err != nil {
			return config, errors.New("字幕搜索步骤配置无效")
		}
	}
	if config.SkipMarkers == nil {
		config.SkipMarkers = []string{"-C"}
	}
	if len(config.SkipMarkers) > 20 {
		return config, errors.New("字幕跳过标记最多配置 20 个")
	}
	markers := make([]string, 0, len(config.SkipMarkers))
	seen := make(map[string]struct{}, len(config.SkipMarkers))
	for _, marker := range config.SkipMarkers {
		marker = strings.TrimSpace(marker)
		if marker == "" || len(marker) > 32 || strings.ContainsAny(marker, "/\\") || strings.ContainsRune(marker, 0) {
			return config, errors.New("字幕跳过标记不能为空、不能包含路径字符且最多 32 字节")
		}
		key := strings.ToUpper(marker)
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		markers = append(markers, marker)
	}
	config.SkipMarkers = markers
	return config, nil
}

func matchingSubtitleSkipMarker(filename string, markers []string) (string, bool) {
	stem := strings.TrimSuffix(filename, filepath.Ext(filename))
	upperStem := strings.ToUpper(stem)
	for _, marker := range markers {
		needle := strings.ToUpper(marker)
		for offset := 0; offset <= len(upperStem)-len(needle); {
			index := strings.Index(upperStem[offset:], needle)
			if index < 0 {
				break
			}
			index += offset
			end := index + len(needle)
			leftOK := index == 0 || subtitleMarkerBoundary(rune(upperStem[index-1])) || subtitleMarkerBoundary(rune(needle[0]))
			rightOK := end == len(upperStem) || subtitleMarkerBoundary(rune(upperStem[end]))
			if leftOK && rightOK {
				return marker, true
			}
			offset = index + 1
		}
	}
	return "", false
}

func subtitleMarkerBoundary(value rune) bool {
	switch value {
	case '-', '_', '.', ' ', '(', ')', '[', ']':
		return true
	default:
		return false
	}
}

func validJavDBListID(value string) bool {
	if value == "" || len(value) > 128 {
		return false
	}
	for _, r := range value {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-') {
			return false
		}
	}
	return true
}

func receiptVideoPaths(libraryRoot string, receipt files.Receipt) ([]string, error) {
	if libraryRoot == "" || receipt.TargetDirectory == "" || filepath.IsAbs(receipt.TargetDirectory) {
		return nil, errors.New("invalid archive receipt directory")
	}
	root, err := filepath.Abs(filepath.Clean(libraryRoot))
	if err != nil {
		return nil, err
	}
	targetDirectory := filepath.Clean(receipt.TargetDirectory)
	if targetDirectory == "." || targetDirectory == ".." || strings.HasPrefix(targetDirectory, ".."+string(filepath.Separator)) {
		return nil, errors.New("archive receipt directory escapes the library root")
	}
	paths := make([]string, 0)
	for _, archived := range receipt.Files {
		if archived.Kind != "video" {
			continue
		}
		if archived.Path == "" || filepath.IsAbs(archived.Path) || strings.ContainsRune(archived.Path, 0) {
			return nil, errors.New("invalid archived video path")
		}
		path := filepath.Clean(archived.Path)
		if path == "." || path == ".." || strings.HasPrefix(path, ".."+string(filepath.Separator)) {
			return nil, errors.New("archived video escapes its target directory")
		}
		absolute := filepath.Join(root, targetDirectory, path)
		relative, relErr := filepath.Rel(root, absolute)
		if relErr != nil || filepath.IsAbs(relative) || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
			return nil, errors.New("archived video escapes the library root")
		}
		paths = append(paths, absolute)
	}
	if len(paths) > 50 {
		return nil, errors.New("too many archived videos")
	}
	return paths, nil
}

func receiptVideoRelativePaths(receipt files.Receipt) ([]string, error) {
	if receipt.TargetDirectory == "" || filepath.IsAbs(receipt.TargetDirectory) || strings.ContainsRune(receipt.TargetDirectory, 0) {
		return nil, errors.New("invalid archive receipt directory")
	}
	targetDirectory := filepath.Clean(filepath.FromSlash(receipt.TargetDirectory))
	if targetDirectory == "." || targetDirectory == ".." || strings.HasPrefix(targetDirectory, ".."+string(filepath.Separator)) {
		return nil, errors.New("archive receipt directory escapes the library root")
	}
	paths := make([]string, 0)
	for _, archived := range receipt.Files {
		if archived.Kind != "video" {
			continue
		}
		if archived.Path == "" || filepath.IsAbs(archived.Path) || strings.ContainsRune(archived.Path, 0) {
			return nil, errors.New("invalid archived video path")
		}
		videoPath := filepath.Clean(filepath.FromSlash(archived.Path))
		if videoPath == "." || videoPath == ".." || strings.HasPrefix(videoPath, ".."+string(filepath.Separator)) {
			return nil, errors.New("archived video escapes its target directory")
		}
		paths = append(paths, filepath.ToSlash(filepath.Join(targetDirectory, videoPath)))
	}
	if len(paths) > 50 {
		return nil, errors.New("too many archived videos")
	}
	return paths, nil
}

func mustJSON(value any) json.RawMessage {
	encoded, _ := json.Marshal(value)
	return encoded
}

func safeWebURL(raw string) bool {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	return err == nil && (parsed.Scheme == "http" || parsed.Scheme == "https") && parsed.Host != "" && parsed.User == nil
}

func safeMetadataError(err error) string {
	var classified *metadata.Error
	if errors.As(err, &classified) {
		return classified.Message
	}
	return "元数据服务未能确认此作品，请检查来源和结果"
}

func metadataReviewMessage(result metadata.Result) string {
	if len(result.Warnings) > 0 {
		return strings.Join(result.Warnings, "；")
	}
	if strings.TrimSpace(result.Metadata.Number) == "" || strings.TrimSpace(result.Metadata.Title) == "" {
		return "元数据缺少作品编号或标题，需要人工补全"
	}
	return "多个来源存在差异或身份不明确，需要人工检查元数据"
}
