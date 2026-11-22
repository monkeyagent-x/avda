// Package workflowruntime runs durable manual and scheduled workflow scans.
package workflowruntime

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"avda/internal/domain"
	"avda/internal/store"
	"avda/internal/workflowscan"
)

const (
	defaultQueueCapacity = 64
	defaultPollInterval  = 30 * time.Second
	maxRunErrorLength    = 2000
	maxScanEntries       = 50_000
)

var (
	ErrQueueFull            = errors.New("workflow scan queue is full")
	ErrSchedulerStopped     = errors.New("workflow scheduler is stopped")
	ErrSchedulerAlreadyRun  = errors.New("workflow scheduler has already run")
	ErrCandidateNotPending  = errors.New("workflow candidate is not pending confirmation resume")
	ErrProcessorUnavailable = errors.New("workflow candidate processor is unavailable")
	errUnsafeImportFile     = errors.New("unsafe import file")
)

// CandidateProcessor executes a discovered candidate against the immutable
// workflow definition captured by run.WorkflowVersion. persistedItem is the
// durable candidate record and carries its current step and operation id, so
// processors can resume work after interruption or confirmation.
type CandidateProcessor interface {
	ProcessCandidate(context.Context, store.Workflow, store.WorkflowRun, workflowscan.Candidate, store.WorkflowCandidate) error
}

// CandidateProcessorFunc adapts a function into CandidateProcessor.
type CandidateProcessorFunc func(context.Context, store.Workflow, store.WorkflowRun, workflowscan.Candidate, store.WorkflowCandidate) error

func (fn CandidateProcessorFunc) ProcessCandidate(ctx context.Context, workflow store.Workflow, run store.WorkflowRun, candidate workflowscan.Candidate, persistedItem store.WorkflowCandidate) error {
	return fn(ctx, workflow, run, candidate, persistedItem)
}

// Scheduler owns one bounded scan queue and serial scan worker. Triggered runs
// are durable in store before they enter this queue; pending or running runs
// are recovered when Run starts.
type Scheduler struct {
	store      *store.Store
	importRoot string
	processor  CandidateProcessor
	queue      chan scanJob

	mu         sync.Mutex
	queued     map[string]struct{}
	active     map[string]struct{}
	runCancels map[string]context.CancelFunc
	lifecycle  schedulerLifecycle

	now          func() time.Time
	pollInterval time.Duration
}

type schedulerLifecycle uint8

const (
	schedulerNew schedulerLifecycle = iota
	schedulerRunning
	schedulerStopped
)

type scanJob struct {
	workflow store.Workflow
	run      store.WorkflowRun
}

// NewScheduler constructs a scheduler using the application's trusted import
// root. The root is never accepted from a workflow request or candidate path.
func NewScheduler(st *store.Store, importRoot string, processor CandidateProcessor) *Scheduler {
	return &Scheduler{
		store:        st,
		importRoot:   importRoot,
		processor:    processor,
		queue:        make(chan scanJob, defaultQueueCapacity),
		queued:       make(map[string]struct{}),
		active:       make(map[string]struct{}),
		runCancels:   make(map[string]context.CancelFunc),
		now:          time.Now,
		pollInterval: defaultPollInterval,
	}
}

func (s *Scheduler) currentImportRoot() string {
	if directories := s.currentDirectoryConfig(); directories.Configured && strings.TrimSpace(directories.ImportRoot) != "" {
		return directories.ImportRoot
	}
	return s.importRoot
}

func (s *Scheduler) currentDirectoryConfig() domain.DirectoryConfig {
	if s == nil || s.store == nil {
		return domain.DirectoryConfig{}
	}
	// The persisted settings row is the source of truth. The in-memory value is
	// retained for startup configurations and as a fallback if the settings row
	// cannot be read.
	if persisted, err := s.store.DirectoryConfig(); err == nil && persisted.Configured {
		return domain.NormalizeDirectoryConfig(persisted)
	}
	active := domain.NormalizeDirectoryConfig(s.store.ActiveDirectoryConfig())
	if active.Configured {
		return active
	}
	return domain.DirectoryConfig{}
}

type importRoot struct {
	id   string
	path string
}

func (s *Scheduler) currentImportRoots() []importRoot {
	return importRootsForConfig(s.currentDirectoryConfig(), s.importRoot)
}

func importRootsForConfig(directories domain.DirectoryConfig, fallback string) []importRoot {
	directories = domain.NormalizeDirectoryConfig(directories)
	if directories.Configured && len(directories.ImportRoots) > 0 {
		roots := make([]importRoot, 0, len(directories.ImportRoots))
		for _, root := range directories.ImportRoots {
			roots = append(roots, importRoot{id: domain.ImportRootID(root), path: root})
		}
		return roots
	}
	if root := strings.TrimSpace(fallback); root != "" {
		return []importRoot{{id: domain.ImportRootID(root), path: root}}
	}
	return nil
}

func (s *Scheduler) importRootByID(run store.WorkflowRun, id string) (importRoot, bool) {
	roots := s.currentImportRoots()
	defaultRoot := s.currentImportRoot()
	if run.DirectoryConfig.Configured {
		roots = importRootsForConfig(run.DirectoryConfig, s.importRoot)
		defaultRoot = run.DirectoryConfig.ImportRoot
	}
	for _, root := range roots {
		if id == root.id || id == "" && root.path == defaultRoot {
			return root, true
		}
	}
	return importRoot{}, false
}

func (s *Scheduler) nextCheckAt() string {
	interval := s.pollInterval
	if interval <= 0 {
		interval = defaultPollInterval
	}
	return s.now().UTC().Add(interval).Format(time.RFC3339Nano)
}

// TriggerWorkflowScan enqueues a manual scan. The HTTP layer has already
// persisted run, so queue pressure is returned to that caller and the run can
// be marked failed there. Repeated delivery of the same run is idempotent.
func (s *Scheduler) TriggerWorkflowScan(ctx context.Context, workflow store.Workflow, run store.WorkflowRun) error {
	if s == nil || s.store == nil {
		return errors.New("workflow scheduler store is unavailable")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if run.ID == "" || workflow.ID == "" || run.WorkflowID != workflow.ID || run.Trigger != "manual" {
		return errors.New("invalid manual workflow scan request")
	}
	return s.enqueue(ctx, scanJob{workflow: workflow, run: run}, false)
}

// TriggerReleaseWorkflow persists and queues one idempotent workflow event for
// a discovered release. A release can be handled once by every distinct flow.
func (s *Scheduler) TriggerReleaseWorkflow(ctx context.Context, workflowID string, item domain.ReleaseItem) error {
	if s == nil || s.store == nil {
		return errors.New("workflow scheduler store is unavailable")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	workflow, err := s.store.GetWorkflow(workflowID)
	if err != nil {
		return err
	}
	run, _, inserted, err := s.store.CreateReleaseWorkflowCandidate(workflow.ID, item)
	if err != nil || !inserted {
		return err
	}
	return s.enqueue(ctx, scanJob{workflow: workflow, run: run}, false)
}

// ResumeCandidate queues one candidate that a confirmation handler has
// already returned to pending status. Processing is asynchronous so the
// confirmation request does not wait for a potentially long-running workflow.
func (s *Scheduler) ResumeCandidate(_ context.Context, runID, candidateID string) error {
	if s == nil || s.store == nil {
		return errors.New("workflow scheduler store is unavailable")
	}
	if strings.TrimSpace(runID) == "" || strings.TrimSpace(candidateID) == "" {
		return errors.New("workflow run and candidate IDs are required")
	}
	run, err := s.store.GetWorkflowRun(runID)
	if err != nil {
		return err
	}
	persistedItem, err := s.store.GetWorkflowCandidate(candidateID)
	if err != nil {
		return err
	}
	if persistedItem.RunID != run.ID || persistedItem.WorkflowID != run.WorkflowID {
		return errors.New("workflow candidate does not belong to the requested run")
	}
	if persistedItem.Status != "pending" {
		return ErrCandidateNotPending
	}
	if run.Status == "failed" || run.Status == "succeeded" {
		if err = s.store.ReopenWorkflowRun(run.ID); err != nil {
			return err
		}
		run, err = s.store.GetWorkflowRun(run.ID)
		if err != nil {
			return err
		}
	}
	if run.Status != "pending" && run.Status != "running" {
		return errors.New("workflow run is no longer resumable")
	}
	if _, err = s.store.GetWorkflowVersion(run.WorkflowID, run.WorkflowVersion); err != nil {
		return err
	}
	// Confirmation is durable before this seam is called. Ignore request
	// cancellation and queue saturation: an already queued/active run will pick
	// up the pending item, while startup recovery retries it if the bounded queue
	// is temporarily full or the scheduler is shutting down.
	err = s.enqueue(context.Background(), scanJob{run: run}, false)
	if errors.Is(err, ErrQueueFull) || errors.Is(err, ErrSchedulerStopped) {
		return nil
	}
	return err
}

// Run recovers unfinished durable runs, schedules workflows whose configured
// scan interval has elapsed, and consumes the queue until ctx is cancelled.
func (s *Scheduler) Run(ctx context.Context) error {
	if s == nil || s.store == nil {
		return errors.New("workflow scheduler store is unavailable")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	if s.lifecycle != schedulerNew {
		s.mu.Unlock()
		return ErrSchedulerAlreadyRun
	}
	s.lifecycle = schedulerRunning
	s.mu.Unlock()

	workerCtx, cancelWorker := context.WithCancel(ctx)
	workerDone := make(chan struct{})
	workerErr := make(chan error, 1)
	go func() {
		defer close(workerDone)
		if err := s.work(workerCtx); err != nil {
			select {
			case workerErr <- err:
			default:
			}
		}
	}()

	stop := func() {
		cancelWorker()
		<-workerDone
		s.mu.Lock()
		s.lifecycle = schedulerStopped
		s.mu.Unlock()
	}

	if err := s.recoverUnfinished(ctx); err != nil {
		stop()
		return err
	}
	if err := s.scheduleDue(ctx, s.now().UTC()); err != nil {
		stop()
		return err
	}
	interval := s.pollInterval
	if interval <= 0 {
		interval = defaultPollInterval
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			stop()
			return nil
		case err := <-workerErr:
			stop()
			return err
		case <-ticker.C:
			if err := s.recoverUnfinished(ctx); err != nil {
				stop()
				return err
			}
			if err := s.scheduleDue(ctx, s.now().UTC()); err != nil {
				stop()
				return err
			}
		}
	}
}

func (s *Scheduler) work(ctx context.Context) error {
	for {
		select {
		case <-ctx.Done():
			return nil
		case job := <-s.queue:
			runID := job.run.ID
			runCtx, cancel := s.beginQueued(ctx, runID)
			processErr := s.processRun(runCtx, job.run)
			cancel()
			if processErr != nil {
				if s.runCancelled(runID) {
					s.releaseActive(runID)
					continue
				}
				s.releaseActive(runID)
				return fmt.Errorf("process workflow run %s: %w", runID, processErr)
			}
			s.releaseActive(runID)
			if err := s.requeuePending(ctx, job); err != nil {
				return fmt.Errorf("requeue pending candidates for workflow run %s: %w", runID, err)
			}
		}
	}
}

func (s *Scheduler) enqueue(ctx context.Context, job scanJob, wait bool) error {
	runID := job.run.ID
	if !wait {
		// The non-blocking manual path can hold the mutex through its send. This
		// ensures concurrent duplicate deliveries observe the same outcome if
		// the bounded queue is full.
		s.mu.Lock()
		if s.lifecycle == schedulerStopped {
			s.mu.Unlock()
			return ErrSchedulerStopped
		}
		if _, exists := s.queued[runID]; exists {
			s.mu.Unlock()
			return nil
		}
		if _, exists := s.active[runID]; exists {
			s.mu.Unlock()
			return nil
		}
		s.queued[runID] = struct{}{}
		select {
		case s.queue <- job:
			s.mu.Unlock()
			return nil
		case <-ctx.Done():
			delete(s.queued, runID)
			s.mu.Unlock()
			return ctx.Err()
		default:
			delete(s.queued, runID)
			s.mu.Unlock()
			return ErrQueueFull
		}
	}
	s.mu.Lock()
	if s.lifecycle == schedulerStopped {
		s.mu.Unlock()
		return ErrSchedulerStopped
	}
	if _, exists := s.queued[runID]; exists {
		s.mu.Unlock()
		return nil
	}
	if _, exists := s.active[runID]; exists {
		s.mu.Unlock()
		return nil
	}
	s.queued[runID] = struct{}{}
	s.mu.Unlock()

	removeQueued := func() {
		s.mu.Lock()
		delete(s.queued, runID)
		s.mu.Unlock()
	}
	select {
	case s.queue <- job:
		return nil
	case <-ctx.Done():
		removeQueued()
		return ctx.Err()
	}
}

// requeuePending schedules a second pass when a confirmation was accepted
// while another candidate in the same durable run was being processed. Queue
// saturation is left for the normal unfinished-run recovery poll to handle.
func (s *Scheduler) requeuePending(ctx context.Context, job scanJob) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return nil
	}
	run, err := s.store.GetWorkflowRun(job.run.ID)
	if err != nil {
		return err
	}
	if run.Status != "running" && run.Status != "pending" {
		return nil
	}
	items, err := s.store.ListWorkflowCandidates(run.ID)
	if err != nil {
		return err
	}
	for _, item := range items {
		if item.Status == "pending" {
			if err = s.enqueue(ctx, scanJob{workflow: job.workflow, run: run}, false); errors.Is(err, ErrQueueFull) || errors.Is(err, ErrSchedulerStopped) {
				return nil
			}
			return err
		}
	}
	return nil
}

func (s *Scheduler) beginQueued(parent context.Context, runID string) (context.Context, context.CancelFunc) {
	runCtx, cancel := context.WithCancel(parent)
	s.mu.Lock()
	delete(s.queued, runID)
	s.active[runID] = struct{}{}
	s.runCancels[runID] = cancel
	s.mu.Unlock()
	return runCtx, cancel
}

func (s *Scheduler) releaseActive(runID string) {
	s.mu.Lock()
	delete(s.active, runID)
	delete(s.runCancels, runID)
	s.mu.Unlock()
}

// CancelWorkflowRun interrupts an active worker. Durable run, candidate, and
// operation state is cancelled by Store.CancelWorkflowRun before this method
// is called; queued jobs observe that terminal state when dequeued.
func (s *Scheduler) CancelWorkflowRun(runID string) {
	s.mu.Lock()
	cancel := s.runCancels[runID]
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (s *Scheduler) recoverUnfinished(ctx context.Context) error {
	runs, err := s.store.ListUnfinishedWorkflowRuns()
	if err != nil {
		return err
	}
	for _, run := range runs {
		if run.NextCheckAt != "" {
			dueAt, parseErr := time.Parse(time.RFC3339Nano, run.NextCheckAt)
			if parseErr == nil && dueAt.After(s.now().UTC()) {
				continue
			}
		}
		if err = s.enqueue(ctx, scanJob{run: run}, true); err != nil {
			return err
		}
	}
	return nil
}

func (s *Scheduler) scheduleDue(ctx context.Context, now time.Time) error {
	workflows, err := s.store.ListWorkflows()
	if err != nil {
		return err
	}
	for _, workflow := range workflows {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !workflow.Enabled || workflow.Trigger != "media" || !workflow.Scan.Enabled || workflow.Scan.IntervalMinutes <= 0 {
			continue
		}
		latest, latestErr := s.store.LatestScheduledWorkflowRun(workflow.ID)
		if latestErr == nil {
			if latest.Status == "pending" || latest.Status == "running" {
				continue
			}
			createdAt, parseErr := time.Parse(time.RFC3339Nano, latest.CreatedAt)
			if parseErr != nil {
				return fmt.Errorf("parse latest scheduled run timestamp for workflow %s: %w", workflow.ID, parseErr)
			}
			if now.Sub(createdAt) < time.Duration(workflow.Scan.IntervalMinutes)*time.Minute {
				continue
			}
		} else if !errors.Is(latestErr, sql.ErrNoRows) {
			return latestErr
		}

		run, createErr := s.store.CreateWorkflowRun(workflow.ID, "schedule")
		if errors.Is(createErr, store.ErrWorkflowUnavailable) {
			// The definition may have been disabled between ListWorkflows and the
			// durable create. A later poll will re-evaluate it.
			continue
		}
		if createErr != nil {
			return createErr
		}
		if err = s.enqueue(ctx, scanJob{workflow: workflow, run: run}, true); err != nil {
			return err
		}
	}
	return nil
}

func (s *Scheduler) processRun(ctx context.Context, requested store.WorkflowRun) error {
	run, err := s.store.GetWorkflowRun(requested.ID)
	if err != nil {
		return err
	}
	if run.Status == "pending" {
		if err = s.store.StartWorkflowRun(run.ID); err != nil {
			if ctx.Err() != nil || s.runCancelled(run.ID) {
				return nil
			}
			return err
		}
		run.Status = "running"
	} else if run.Status != "running" {
		return nil
	}
	if err = s.store.UpdateWorkflowRunProgress(run.ID, "", ""); err != nil {
		return err
	}
	workflow, err := s.store.GetWorkflowVersion(run.WorkflowID, run.WorkflowVersion)
	if err != nil {
		return s.finishFailedRunIfTerminal(run, "load pinned workflow version: "+err.Error())
	}
	if run.Source == "aria2" {
		return s.processAria2Run(ctx, workflow, run)
	}
	if run.Source == "release_watch" {
		return s.processReleaseWatchRun(ctx, workflow, run)
	}

	prior, err := s.store.LoadWorkflowScanObservations(run.WorkflowID)
	if err != nil {
		return s.finishFailedRunIfTerminal(run, "load scan observations: "+err.Error())
	}
	stableWindow := time.Duration(workflow.Scan.StableSeconds) * time.Second
	if stableWindow == 0 {
		// Zero means no additional wait; scanner still requires an unchanged
		// prior observation, so a brand-new file is never processed immediately.
		stableWindow = time.Nanosecond
	}
	roots := s.currentImportRoots()
	if run.DirectoryConfig.Configured {
		roots = importRootsForConfig(run.DirectoryConfig, s.importRoot)
	}
	result := workflowscan.Result{Complete: len(roots) > 0}
	perRootEntries := maxScanEntries / max(1, len(roots))
	perRootCandidates := 10_000 / max(1, len(roots))
	for _, root := range roots {
		rootPrefix := root.id + "/"
		rootPrior := make(map[string]workflowscan.Observation)
		for key, observation := range prior {
			if strings.HasPrefix(key, rootPrefix) {
				observation.Path = strings.TrimPrefix(key, rootPrefix)
				rootPrior[observation.Path] = observation
			}
		}
		part := workflowscan.Scan(ctx, workflowscan.Config{
			Root: root.path, Recursive: workflow.Scan.Recursive, ExtractJAVNumber: true,
			MaxEntries: perRootEntries, MaxCandidates: perRootCandidates,
		}, rootPrior, s.now().UTC(), stableWindow)
		result.VisitedEntries += part.VisitedEntries
		result.WaitingForStability += part.WaitingForStability
		result.SkippedIncomplete += part.SkippedIncomplete
		if !part.Complete {
			result.Complete = false
			result.Issues = append(result.Issues, part.Issues...)
			continue
		}
		for _, observation := range part.Observations {
			stored := observation
			stored.Path = rootPrefix + observation.Path
			result.Observations = append(result.Observations, stored)
		}
		for _, candidate := range part.Candidates {
			candidate.RootID = root.id
			result.Candidates = append(result.Candidates, candidate)
		}
	}
	if !result.Complete {
		result.Candidates = nil
	}
	scanFailure := ""
	if !result.Complete {
		if ctx.Err() != nil {
			// Leave the durable run running. Startup recovery will retry it with
			// the last complete observations after a graceful shutdown.
			return nil
		}
		scanFailure = formatIssues(result.Issues)
		if scanFailure == "" {
			scanFailure = "media scan did not complete"
		}
	} else {
		if ctx.Err() != nil || s.runCancelled(run.ID) {
			return nil
		}
		if err = s.store.ReplaceWorkflowScanObservations(run.WorkflowID, result.Observations); err != nil {
			return s.finishFailedRunIfTerminal(run, "persist scan observations: "+err.Error())
		}
		if result.WaitingForStability > 0 {
			message := fmt.Sprintf("%d 个视频仍在等待文件稳定；任务会自动复查并继续。", result.WaitingForStability)
			if result.SkippedIncomplete > 0 {
				message = fmt.Sprintf("%d 个视频仍在等待文件稳定，另跳过 %d 个未下载完成的文件；任务会自动复查并继续。", result.WaitingForStability, result.SkippedIncomplete)
			}
			if err = s.store.UpdateWorkflowRunProgress(run.ID, message, s.nextCheckAt()); err != nil {
				return err
			}
		} else {
			message := ""
			if result.SkippedIncomplete > 0 {
				message = fmt.Sprintf("扫描完成，跳过 %d 个仍在下载的文件。", result.SkippedIncomplete)
			}
			if err = s.store.UpdateWorkflowRunProgress(run.ID, message, ""); err != nil {
				return err
			}
		}
		for _, candidate := range result.Candidates {
			if _, _, err = s.store.CreateWorkflowCandidate(run.ID, candidate); err != nil {
				if ctx.Err() != nil || s.runCancelled(run.ID) {
					return nil
				}
				return s.finishFailedRunIfTerminal(run, "persist scan candidate: "+err.Error())
			}
		}
	}

	items, err := s.store.ListWorkflowCandidates(run.ID)
	if err != nil {
		return err
	}
	for _, item := range items {
		if ctx.Err() != nil {
			// Running candidates retain their persisted step and operation id for
			// restart recovery; unstarted candidates remain discovered/pending.
			return nil
		}
		if item.Status != "discovered" && item.Status != "pending" && item.Status != "running" {
			continue
		}
		if processErr := s.startCandidate(ctx, workflow, run, item); processErr != nil {
			if ctx.Err() != nil {
				return nil
			}
			updated, getErr := s.store.GetWorkflowCandidate(item.ID)
			if getErr != nil {
				return getErr
			}
			if updated.Status != "failed" && updated.Status != "cancelled" {
				return processErr
			}
		}
	}
	if ctx.Err() != nil {
		return nil
	}
	if scanFailure == "" && result.WaitingForStability > 0 {
		return nil
	}
	if scanFailure != "" {
		finalItems, listErr := s.store.ListWorkflowCandidates(run.ID)
		if listErr != nil {
			return listErr
		}
		for _, item := range finalItems {
			switch item.Status {
			case "needs_confirmation", "discovered", "pending", "running":
				// Keep the run open while a durable candidate still needs work. A
				// later confirmation or recovery pass can finish the candidate.
				return nil
			}
		}
		return s.finishRun(run, "failed", len(finalItems), scanFailure)
	}
	return s.finishRunIfDone(run.ID)
}

func (s *Scheduler) processReleaseWatchRun(ctx context.Context, workflow store.Workflow, run store.WorkflowRun) error {
	if workflow.Trigger != "release_watch" {
		return s.finishFailedRunIfTerminal(run, "pinned workflow is not configured for release-watch events")
	}
	items, err := s.store.ListWorkflowCandidates(run.ID)
	if err != nil {
		return s.finishFailedRunIfTerminal(run, "load release-watch candidates: "+err.Error())
	}
	for _, item := range items {
		if ctx.Err() != nil {
			return nil
		}
		if item.Status != "discovered" && item.Status != "pending" && item.Status != "running" {
			continue
		}
		if processErr := s.startCandidate(ctx, workflow, run, item); processErr != nil {
			if ctx.Err() != nil {
				return nil
			}
			updated, getErr := s.store.GetWorkflowCandidate(item.ID)
			if getErr != nil {
				return getErr
			}
			if updated.Status != "failed" && updated.Status != "cancelled" {
				return processErr
			}
		}
	}
	if ctx.Err() != nil {
		return nil
	}
	return s.finishRunIfDone(run.ID)
}

func (s *Scheduler) processAria2Run(ctx context.Context, workflow store.Workflow, run store.WorkflowRun) error {
	events, err := s.store.ListAria2WorkflowEvents(run.ID)
	if err != nil {
		return s.finishFailedRunIfTerminal(run, "load aria2 completion events: "+err.Error())
	}
	stableWindow := time.Duration(workflow.Scan.StableSeconds) * time.Second
	for _, event := range events {
		if ctx.Err() != nil {
			return nil
		}
		if event.Status != "pending" {
			continue
		}
		root, rootAvailable := s.importRootByID(run, event.SourceRootID)
		if !rootAvailable {
			_ = s.store.MarkAria2WorkflowEvent(event.ID, "failed", "aria2 文件所属的导入目录已不再配置")
			continue
		}
		info, statErr := stableImportFile(root.path, event.Path)
		if statErr != nil {
			if errors.Is(statErr, errUnsafeImportFile) {
				_ = s.store.MarkAria2WorkflowEvent(event.ID, "failed", "aria2 文件路径不在可信的普通文件范围内，已停止处理")
			}
			// A completion callback can arrive just before the filesystem exposes
			// the final file. Keep the run durable and observe it again next poll.
			continue
		}
		observed, stable, observeErr := s.store.ObserveAria2WorkflowEvent(event.ID, info.Size(), info.ModTime(), s.now().UTC(), stableWindow)
		if observeErr != nil {
			return s.finishFailedRunIfTerminal(run, "persist aria2 file stability observation: "+observeErr.Error())
		}
		if !stable {
			continue
		}
		if observed.ObservedSize != event.ExpectedSize {
			_ = s.store.MarkAria2WorkflowEvent(event.ID, "failed", "aria2 报告的完成大小与稳定后的本地文件大小不一致，已停止处理")
			continue
		}
		candidate := workflowscan.Candidate{Observation: workflowscan.Observation{
			Path: observed.Path, Size: observed.ObservedSize, ModTime: observed.ObservedMTime,
			FirstSeenAt: observed.FirstSeenAt, LastSeenAt: observed.LastSeenAt,
		}, RootID: root.id, JAVNumber: workflowscan.ExtractJAVNumberFromPath(observed.Path)}
		if _, _, err = s.store.CreateWorkflowCandidate(run.ID, candidate); err != nil {
			if ctx.Err() != nil || s.runCancelled(run.ID) {
				return nil
			}
			return s.finishFailedRunIfTerminal(run, "persist aria2 workflow candidate: "+err.Error())
		}
		if err = s.store.MarkAria2WorkflowEvent(event.ID, "candidate_created", ""); err != nil {
			return s.finishFailedRunIfTerminal(run, "mark aria2 event candidate created: "+err.Error())
		}
	}

	items, err := s.store.ListWorkflowCandidates(run.ID)
	if err != nil {
		return err
	}
	for _, item := range items {
		if ctx.Err() != nil {
			return nil
		}
		if item.Status != "discovered" && item.Status != "pending" && item.Status != "running" {
			continue
		}
		if processErr := s.startCandidate(ctx, workflow, run, item); processErr != nil {
			if ctx.Err() != nil {
				return nil
			}
			updated, getErr := s.store.GetWorkflowCandidate(item.ID)
			if getErr != nil {
				return getErr
			}
			if updated.Status != "failed" && updated.Status != "cancelled" {
				return processErr
			}
		}
	}
	if ctx.Err() != nil {
		return nil
	}
	events, err = s.store.ListAria2WorkflowEvents(run.ID)
	if err != nil {
		return err
	}
	for _, event := range events {
		if event.Status == "failed" {
			return s.finishFailedRunIfTerminal(run, event.Error)
		}
	}
	pending, err := s.store.HasPendingAria2WorkflowEvents(run.ID)
	if err != nil {
		return err
	}
	if pending {
		pendingCount := 0
		for _, event := range events {
			if event.Status == "pending" {
				pendingCount++
			}
		}
		if err = s.store.UpdateWorkflowRunProgress(run.ID, fmt.Sprintf("%d 个下载文件正在等待落盘稳定；任务会自动复查。", pendingCount), s.nextCheckAt()); err != nil {
			return err
		}
		return nil
	}
	return s.finishRunIfDone(run.ID)
}

func stableImportFile(importRoot, relativePath string) (os.FileInfo, error) {
	cleaned, err := store.NormalizeWorkflowScanPath(relativePath)
	if err != nil || filepath.ToSlash(filepath.Clean(filepath.FromSlash(relativePath))) != cleaned {
		return nil, errUnsafeImportFile
	}
	root, err := filepath.Abs(filepath.Clean(importRoot))
	if err != nil {
		return nil, errUnsafeImportFile
	}
	rootInfo, err := os.Lstat(root)
	if err != nil || !rootInfo.IsDir() || rootInfo.Mode()&os.ModeSymlink != 0 {
		return nil, errUnsafeImportFile
	}
	openedRoot, err := os.OpenRoot(root)
	if err != nil {
		return nil, errUnsafeImportFile
	}
	defer openedRoot.Close()
	openedInfo, err := openedRoot.Stat(".")
	if err != nil || !os.SameFile(rootInfo, openedInfo) {
		return nil, errUnsafeImportFile
	}
	parts := strings.Split(filepath.FromSlash(cleaned), string(filepath.Separator))
	relative := ""
	var finalInfo os.FileInfo
	for index, part := range parts {
		relative = filepath.Join(relative, part)
		info, statErr := openedRoot.Lstat(relative)
		if statErr != nil {
			return nil, statErr
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, errUnsafeImportFile
		}
		if index < len(parts)-1 && !info.IsDir() {
			return nil, errUnsafeImportFile
		}
		if index == len(parts)-1 && !info.Mode().IsRegular() {
			return nil, errUnsafeImportFile
		}
		finalInfo = info
	}
	file, err := openedRoot.Open(relative)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	actualInfo, err := file.Stat()
	if err != nil || !actualInfo.Mode().IsRegular() || !os.SameFile(finalInfo, actualInfo) {
		return nil, errUnsafeImportFile
	}
	return actualInfo, nil
}

func (s *Scheduler) startCandidate(ctx context.Context, workflow store.Workflow, run store.WorkflowRun, item store.WorkflowCandidate) error {
	// A pending item with a current step is the durable approval marker used by
	// confirmation handlers. Leave it pending for the processor to consume.
	if item.Status == "pending" && item.CurrentStep != "" {
		return s.processCandidateID(ctx, workflow, run, item.ID)
	}
	if err := s.store.UpdateWorkflowCandidate(item.ID, "running", item.CurrentStep, item.OperationID, ""); err != nil {
		return err
	}
	return s.processCandidateID(ctx, workflow, run, item.ID)
}

func (s *Scheduler) processCandidateID(ctx context.Context, workflow store.Workflow, run store.WorkflowRun, candidateID string) error {
	item, err := s.store.GetWorkflowCandidate(candidateID)
	if err != nil {
		return err
	}
	if s.processor == nil {
		err := ErrProcessorUnavailable
		if updateErr := s.store.UpdateWorkflowCandidate(item.ID, "failed", item.CurrentStep, item.OperationID, err.Error()); updateErr != nil {
			return updateErr
		}
		return err
	}
	candidate := candidateFromPersisted(item)
	err = s.processor.ProcessCandidate(ctx, workflow, run, candidate, item)
	if err != nil {
		if ctx.Err() != nil {
			// Keep running status and progress so a later scheduler can resume the
			// processor from the same candidate step.
			return ctx.Err()
		}
		updated, getErr := s.store.GetWorkflowCandidate(item.ID)
		if getErr != nil {
			return getErr
		}
		if candidateOutcomePersisted(updated.Status) {
			// The processor may have persisted a more specific outcome (including
			// the actual failing node and operation ID) before returning its error.
			return nil
		}
		if updateErr := s.store.UpdateWorkflowCandidate(updated.ID, "failed", updated.CurrentStep, updated.OperationID, truncate(err.Error(), maxRunErrorLength)); updateErr != nil {
			return updateErr
		}
		return err
	}
	updated, err := s.store.GetWorkflowCandidate(item.ID)
	if err != nil {
		return err
	}
	// A processor can stop at a confirmation node or persist another terminal
	// outcome. Succeeded is only the default when it left the item running.
	if updated.Status == "running" {
		return s.store.UpdateWorkflowCandidate(item.ID, "succeeded", updated.CurrentStep, updated.OperationID, "")
	}
	return nil
}

func candidateOutcomePersisted(status string) bool {
	switch status {
	case "failed", "needs_review", "succeeded", "cancelled", "skipped":
		return true
	default:
		return false
	}
}

func (s *Scheduler) finishRun(run store.WorkflowRun, status string, candidateCount int, message string) error {
	return s.store.FinishWorkflowRun(run.ID, status, candidateCount, truncate(message, maxRunErrorLength))
}

func (s *Scheduler) runCancelled(runID string) bool {
	run, err := s.store.GetWorkflowRun(runID)
	return err == nil && run.Status == "cancelled"
}

func (s *Scheduler) finishRunIfDone(runID string) error {
	run, err := s.store.GetWorkflowRun(runID)
	if err != nil {
		return err
	}
	if run.Status != "running" && run.Status != "pending" {
		return nil
	}
	items, err := s.store.ListWorkflowCandidates(runID)
	if err != nil {
		return err
	}
	failed := 0
	for _, item := range items {
		switch item.Status {
		case "succeeded", "failed", "cancelled", "skipped", "needs_review":
			if item.Status == "failed" {
				failed++
			}
		case "needs_confirmation", "discovered", "pending", "running":
			return nil
		default:
			return nil
		}
	}
	if failed > 0 {
		return s.finishRun(run, "failed", len(items), fmt.Sprintf("%d candidate(s) failed; review candidate status and error", failed))
	}
	return s.finishRun(run, "succeeded", len(items), "")
}

func (s *Scheduler) finishFailedRunIfTerminal(run store.WorkflowRun, message string) error {
	items, err := s.store.ListWorkflowCandidates(run.ID)
	if err != nil {
		return err
	}
	for _, item := range items {
		switch item.Status {
		case "needs_confirmation", "discovered", "pending", "running":
			return nil
		}
	}
	return s.finishRun(run, "failed", len(items), message)
}

func candidateFromPersisted(item store.WorkflowCandidate) workflowscan.Candidate {
	return workflowscan.Candidate{
		RootID: item.SourceRootID,
		Observation: workflowscan.Observation{
			Path:    item.SourcePath,
			Size:    item.Size,
			ModTime: item.ModTime,
		},
		JAVNumber:     item.Identity,
		ReleaseItemID: item.ReleaseItemID,
		ReleaseTitle:  item.ReleaseItemTitle,
	}
}

func formatIssues(issues []workflowscan.Issue) string {
	var builder strings.Builder
	for _, issue := range issues {
		if builder.Len() >= maxRunErrorLength {
			break
		}
		if builder.Len() > 0 {
			builder.WriteString("; ")
		}
		if issue.Path == "" {
			builder.WriteString(issue.Message)
		} else {
			builder.WriteString(issue.Path)
			builder.WriteString(": ")
			builder.WriteString(issue.Message)
		}
	}
	return truncate(builder.String(), maxRunErrorLength)
}

func truncate(message string, max int) string {
	if len(message) <= max {
		return message
	}
	message = message[:max]
	for len(message) > 0 && !utf8.ValidString(message) {
		message = message[:len(message)-1]
	}
	return message
}
