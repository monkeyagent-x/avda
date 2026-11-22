package httpapi

import (
	"encoding/json"
	"net/http"
	"sort"
	"strings"
	"time"

	"avda/internal/domain"
)

type workbenchItem struct {
	Source    string `json:"source"`
	ID        string `json:"id"`
	Identity  string `json:"identity"`
	Title     string `json:"title,omitempty"`
	CoverURL  string `json:"cover_url,omitempty"`
	Kind      string `json:"kind"`
	Status    string `json:"status"`
	Step      string `json:"step,omitempty"`
	UpdatedAt string `json:"updated_at"`
	Message   string `json:"message,omitempty"`
}

func (s *server) workbench(w http.ResponseWriter, r *http.Request) {
	operationCounts, err := s.store.OperationCounts()
	if err != nil {
		problem(w, err)
		return
	}
	operations, err := s.store.WorkbenchOperations(100)
	if err != nil {
		problem(w, err)
		return
	}
	items := make([]workbenchItem, 0, len(operations))
	for _, operation := range operations {
		var progress domain.OperationProgress
		_ = json.Unmarshal(operation.Progress, &progress)
		message := operation.ErrorMessage
		if message == "" {
			switch operation.Status {
			case "needs_review":
				message = "此操作等待人工核对。"
			case "failed":
				message = "操作已停止；打开记录查看失败原因和可用恢复方式。"
			}
		}
		message = compactWorkbenchMessage(message)
		items = append(items, workbenchItem{
			Source: "operation", ID: operation.ID, Identity: operation.MediaKey,
			Title: operation.Title, CoverURL: operation.CoverURL,
			Kind: operation.Kind, Status: operation.Status, Step: progress.Phase,
			UpdatedAt: operation.UpdatedAt, Message: message,
		})
	}
	sort.SliceStable(items, func(i, j int) bool {
		leftRank, rightRank := workbenchStatusRank(items[i].Status), workbenchStatusRank(items[j].Status)
		if leftRank != rightRank {
			return leftRank < rightRank
		}
		left, leftErr := time.Parse(time.RFC3339Nano, items[i].UpdatedAt)
		right, rightErr := time.Parse(time.RFC3339Nano, items[j].UpdatedAt)
		if leftErr == nil && rightErr == nil && !left.Equal(right) {
			return left.After(right)
		}
		return items[i].ID < items[j].ID
	})
	if len(items) > 100 {
		items = items[:100]
	}

	write(w, http.StatusOK, map[string]any{
		"checked_at":       time.Now().UTC().Format(time.RFC3339Nano),
		"operation_counts": operationCounts,
		"items":            items,
	})
}

func workbenchStatusRank(status string) int {
	switch status {
	case "needs_review":
		return 0
	case "needs_confirmation":
		return 0
	case "failed":
		return 1
	case "running":
		return 2
	case "pending":
		return 3
	case "retry_wait":
		return 4
	default:
		return 5
	}
}

func compactWorkbenchMessage(value string) string {
	value = strings.Join(strings.Fields(value), " ")
	runes := []rune(value)
	if len(runes) > 240 {
		return string(runes[:239]) + "…"
	}
	return value
}
