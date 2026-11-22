package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"avda/internal/integrations/notion"
	"avda/internal/store"
)

const notionDataSourcePreference = "notion_data_source_id"

type notionUpsertOperationInput struct {
	WorkContextID  string            `json:"work_context_id,omitempty"`
	Number         string            `json:"number"`
	Title          *string           `json:"title,omitempty"`
	Actors         *[]string         `json:"actors,omitempty"`
	Tags           *[]string         `json:"tags,omitempty"`
	Date           *notion.DateRange `json:"date,omitempty"`
	DownloadStatus *string           `json:"download_status,omitempty"`
	URL            *string           `json:"url,omitempty"`
	AllowCreate    bool              `json:"allow_create"`
}

func (s *server) createNotionUpsertOperation(w http.ResponseWriter, r *http.Request) {
	if s.opts.Notion == nil || !s.opts.Notion.Configured() {
		fail(w, http.StatusServiceUnavailable, "notion_not_configured", "请先配置 Notion Token 并选择一个 data source")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	var input notionUpsertOperationInput
	decodeErr := decoder.Decode(&input)
	if decodeErr == nil {
		decodeErr = decoder.Decode(&struct{}{})
		if decodeErr == io.EOF {
			decodeErr = nil
		}
	}
	input.Number = strings.TrimSpace(input.Number)
	if decodeErr != nil || input.Number == "" || len([]rune(input.Number)) > 200 {
		fail(w, http.StatusBadRequest, "invalid_request", "请提供有效的作品编号")
		return
	}
	if err := validateWorkContextIdentity(s.store, input.WorkContextID, input.Number); err != nil {
		fail(w, http.StatusConflict, "work_context_mismatch", "作品工作台编号已变化或上下文不可用，请刷新工作台后重试")
		return
	}
	if !input.AllowCreate && input.Title == nil && input.Actors == nil && input.Tags == nil && input.Date == nil && input.DownloadStatus == nil && input.URL == nil {
		fail(w, http.StatusBadRequest, "invalid_request", "请至少填写一个需要更新的 Notion 字段")
		return
	}
	operationInput, err := json.Marshal(input)
	if err != nil {
		fail(w, http.StatusBadRequest, "invalid_request", "Notion 录入参数无效")
		return
	}
	operation, err := s.store.CreateOperation(store.NewOperation{
		Kind:          "notion.upsert",
		MediaKey:      input.Number,
		WorkContextID: input.WorkContextID,
		Input:         operationInput,
		MaxAttempts:   1,
	})
	if err != nil {
		fail(w, http.StatusInternalServerError, "operation_store_failed", "无法保存 Notion 录入操作")
		return
	}
	go s.executeOperation(operation.ID, operation.Input)
	w.Header().Set("Location", "/api/v1/operations/"+operation.ID)
	write(w, http.StatusAccepted, map[string]any{"operation": operation})
}

func (s *server) executeNotionUpsertOperation(parent context.Context, id string, inputJSON []byte) {
	if !s.acquireOperationSlot(parent) {
		return
	}
	defer func() { <-s.operationSlots }()
	if err := s.store.StartOperation(id); err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(parent, 45*time.Second)
	defer cancel()
	var input notionUpsertOperationInput
	if err := json.Unmarshal(inputJSON, &input); err != nil || strings.TrimSpace(input.Number) == "" {
		_ = s.store.FinishOperation(id, "failed", "invalid_input", "Notion 录入参数无法读取", nil)
		return
	}
	record := notion.WritableRecord{Number: input.Number}
	if input.Title != nil {
		record.Title = notion.Field[string]{Set: true, Value: *input.Title}
	}
	if input.Actors != nil {
		record.Actors = notion.Field[[]string]{Set: true, Value: *input.Actors}
	}
	if input.Tags != nil {
		record.Tags = notion.Field[[]string]{Set: true, Value: *input.Tags}
	}
	if input.Date != nil {
		record.Date = notion.Field[notion.DateRange]{Set: true, Value: *input.Date}
	}
	if input.DownloadStatus != nil {
		record.DownloadStatus = notion.Field[string]{Set: true, Value: *input.DownloadStatus}
	}
	if input.URL != nil {
		record.URL = notion.Field[string]{Set: true, Value: *input.URL}
	}
	var result notion.SyncResult
	var err error
	if input.AllowCreate {
		result, err = s.opts.Notion.UpsertByNumber(ctx, record)
	} else {
		result, err = s.opts.Notion.UpdateByNumber(ctx, record)
	}
	if err != nil {
		code := "notion_upsert_failed"
		message := safeIntegrationError(err)
		status := "failed"
		if errors.Is(err, notion.ErrRecordNotFound) {
			code = "notion_record_not_found"
			message = "没有找到这个编号的 Notion 记录，未创建新记录。请重新查询或选择录入/更新。"
		}
		if errors.Is(err, notion.ErrCreateOutcomeUnknown) {
			code = "notion_create_unknown"
			message = "Notion 创建结果暂时无法确认。请先按作品编号查询；确认没有记录后再手动恢复"
			status = "needs_review"
		}
		_ = s.store.FinishOperation(id, status, code, message, nil)
		return
	}
	resultJSON, err := json.Marshal(map[string]any{"page_id": result.PageID, "created": result.Created})
	if err != nil {
		_ = s.store.FinishOperation(id, "failed", "result_encode_failed", "Notion 已返回结果，但无法保存操作回执", nil)
		return
	}
	_ = s.store.FinishOperation(id, "succeeded", "", "", resultJSON)
}

func (s *server) notionSchema(w http.ResponseWriter, r *http.Request) {
	client := s.opts.Notion
	if client == nil || !client.CanAuthenticate() {
		write(w, http.StatusOK, map[string]any{"can_authenticate": false, "configured": false, "can_create_database": false, "data_source_id": "", "properties": []notion.SchemaProperty{}})
		return
	}
	if !client.Configured() {
		write(w, http.StatusOK, map[string]any{"can_authenticate": true, "configured": false, "can_create_database": true, "data_source_id": "", "properties": []notion.SchemaProperty{}})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	schema, err := client.Schema(ctx)
	if err != nil {
		fail(w, http.StatusBadGateway, "notion_schema_failed", safeIntegrationError(err))
		return
	}
	write(w, http.StatusOK, map[string]any{"can_authenticate": true, "configured": true, "can_create_database": true, "data_source_id": schema.DataSourceID, "compatible": schema.Compatible, "properties": schema.Properties})
}

func (s *server) notionCreateDatabase(w http.ResponseWriter, r *http.Request) {
	client := s.opts.Notion
	if client == nil || !client.CanAuthenticate() {
		fail(w, http.StatusServiceUnavailable, "notion_not_configured", "Notion Token 尚未在服务器配置")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 8<<10)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	var input struct {
		ParentPageID string `json:"parent_page_id"`
		Title        string `json:"title"`
		Confirmed    bool   `json:"confirmed"`
	}
	decodeErr := decoder.Decode(&input)
	if decodeErr == nil {
		decodeErr = decoder.Decode(&struct{}{})
		if decodeErr == io.EOF {
			decodeErr = nil
		}
	}
	if decodeErr != nil || !input.Confirmed {
		fail(w, http.StatusBadRequest, "confirmation_required", "请确认创建新 Notion 数据库")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	database, err := client.CreateDatabase(ctx, input.ParentPageID, input.Title)
	if err != nil {
		fail(w, http.StatusBadGateway, "notion_database_create_failed", safeIntegrationError(err))
		return
	}
	previous := client.DataSourceID()
	if err = client.SetDataSourceID(database.DataSourceID); err != nil {
		fail(w, http.StatusInternalServerError, "notion_database_select_failed", "数据库已创建，但无法选中其 data source")
		return
	}
	schema, err := client.Schema(ctx)
	if err != nil || !schema.Compatible {
		_ = client.SetDataSourceID(previous)
		write(w, http.StatusBadGateway, map[string]any{
			"error":    map[string]string{"code": "notion_database_schema_invalid", "message": "数据库已创建，但 Notion 返回的结构未通过兼容性校验；请查看数据库设置后再选择"},
			"database": database,
			"schema":   schema,
		})
		return
	}
	if err = s.store.SaveIntegrationPreference(notionDataSourcePreference, database.DataSourceID); err != nil {
		_ = client.SetDataSourceID(previous)
		write(w, http.StatusOK, map[string]any{"database": database, "selected": false, "persisted": false, "warning": "数据库已创建，但 AVDA 未能保存 data source 设置；可在数据库设置中重试选择。"})
		return
	}
	write(w, http.StatusCreated, map[string]any{"database": database, "selected": true, "persisted": true})
}

func (s *server) notionSelectDataSource(w http.ResponseWriter, r *http.Request) {
	client := s.opts.Notion
	if client == nil || !client.CanAuthenticate() {
		fail(w, http.StatusServiceUnavailable, "notion_not_configured", "Notion Token 尚未在服务器配置")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	var input struct {
		DataSourceID string `json:"data_source_id"`
		Confirmed    bool   `json:"confirmed"`
	}
	decodeErr := decoder.Decode(&input)
	if decodeErr == nil {
		decodeErr = decoder.Decode(&struct{}{})
		if decodeErr == io.EOF {
			decodeErr = nil
		}
	}
	if decodeErr != nil || !input.Confirmed {
		fail(w, http.StatusBadRequest, "confirmation_required", "请确认切换 Notion data source")
		return
	}
	previous := client.DataSourceID()
	if err := client.SetDataSourceID(input.DataSourceID); err != nil {
		fail(w, http.StatusBadRequest, "invalid_data_source", "data source ID 无效")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	schema, err := client.Schema(ctx)
	if err != nil {
		_ = client.SetDataSourceID(previous)
		fail(w, http.StatusBadGateway, "notion_schema_failed", safeIntegrationError(err))
		return
	}
	if !schema.Compatible {
		_ = client.SetDataSourceID(previous)
		write(w, http.StatusConflict, map[string]any{
			"error":  map[string]string{"code": "notion_schema_incompatible", "message": "该 data source 缺少 AVDA 所需的番号或标题属性，未切换当前数据库"},
			"schema": schema,
		})
		return
	}
	if err = s.store.SaveIntegrationPreference(notionDataSourcePreference, schema.DataSourceID); err != nil {
		_ = client.SetDataSourceID(previous)
		fail(w, http.StatusInternalServerError, "notion_settings_failed", "验证成功，但无法保存 Notion data source 设置")
		return
	}
	write(w, http.StatusOK, map[string]any{"configured": true, "data_source_id": schema.DataSourceID, "compatible": schema.Compatible, "properties": schema.Properties})
}

func (s *server) notionSearch(w http.ResponseWriter, r *http.Request) {
	if s.opts.Notion == nil || !s.opts.Notion.Configured() {
		fail(w, http.StatusServiceUnavailable, "notion_not_configured", "Notion 尚未配置 data source")
		return
	}
	limit := 25
	if raw := r.URL.Query().Get("limit"); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil || value < 1 || value > 100 {
			fail(w, http.StatusBadRequest, "invalid_limit", "limit 必须在 1 到 100 之间")
			return
		}
		limit = value
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	result, err := s.opts.Notion.Search(ctx, r.URL.Query().Get("q"), r.URL.Query().Get("cursor"), limit)
	if err != nil {
		fail(w, http.StatusBadGateway, "notion_search_failed", safeIntegrationError(err))
		return
	}
	write(w, http.StatusOK, result)
}
