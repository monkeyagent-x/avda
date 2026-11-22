package releasewatch

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"avda/internal/domain"
	"avda/internal/metadata"
	"avda/internal/store"
)

type javLibraryWantInput struct {
	Number        string `json:"number"`
	ReleaseItemID string `json:"release_item_id"`
}

type javLibraryWantManager interface {
	Configured() bool
	SetWanted(context.Context, string) error
}

func CreateJavLibraryWantOperation(st *store.Store, number, releaseItemID string) (domain.Operation, error) {
	number = metadata.NormalizeNumber(number)
	releaseItemID = strings.TrimSpace(releaseItemID)
	if number == "" || releaseItemID == "" {
		return domain.Operation{}, errors.New("作品编号无效")
	}
	input, err := json.Marshal(javLibraryWantInput{Number: number, ReleaseItemID: releaseItemID})
	if err != nil {
		return domain.Operation{}, err
	}
	return st.CreateOperation(store.NewOperation{Kind: "javlibrary.add_to_wanted", MediaKey: number, GroupID: releaseItemID, Input: input, MaxAttempts: 1})
}

func ExecuteJavLibraryWantOperation(ctx context.Context, st *store.Store, manager javLibraryWantManager, id string, inputJSON []byte) {
	if err := st.StartOperation(id); err != nil {
		return
	}
	var input javLibraryWantInput
	if json.Unmarshal(inputJSON, &input) != nil || metadata.NormalizeNumber(input.Number) == "" || strings.TrimSpace(input.ReleaseItemID) == "" {
		_ = st.FinishOperation(id, "failed", "invalid_input", "JavLibrary 加入想看参数无法读取", nil)
		return
	}
	if manager == nil || !manager.Configured() {
		_ = st.FinishOperation(id, "needs_review", "javlibrary_not_configured", "JavLibrary Cookie 未配置；没有发送修改", nil)
		return
	}
	workCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	if err := manager.SetWanted(workCtx, input.Number); err != nil {
		result, _ := json.Marshal(map[string]any{"number": input.Number, "outcome": "uncertain"})
		_ = st.FinishOperation(id, "needs_review", "javlibrary_want_uncertain", "JavLibrary 未返回可确认的加入结果；请先核对该作品的‘想看’状态，再决定后续操作", result)
		return
	}
	result, _ := json.Marshal(map[string]any{"number": input.Number, "release_item_id": input.ReleaseItemID, "wanted": true})
	_ = st.FinishOperation(id, "succeeded", "", "", result)
}
