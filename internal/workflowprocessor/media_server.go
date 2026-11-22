package workflowprocessor

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"avda/internal/integrations/mediaserver"
)

func (e serviceExecutor) executeMediaServerRefresh(ctx context.Context, inputJSON json.RawMessage) (executionResult, error) {
	if e.mediaServer == nil || !e.mediaServer.Configured() {
		return executionResult{NeedsReview: true, ReviewErrorCode: "media_server_not_configured", ReviewMessage: "没有已启用且配置可用的媒体服务器，请检查集成设置"}, nil
	}
	var input mediaServerRefreshOperationInput
	if err := json.Unmarshal(inputJSON, &input); err != nil || len(input.Paths) == 0 || len(input.Paths) > 50 {
		return executionResult{NeedsReview: true, ReviewErrorCode: "media_server_paths_invalid", ReviewMessage: "没有可核对的媒体服务器视频路径"}, nil
	}
	for _, mediaPath := range input.Paths {
		if !filepath.IsAbs(mediaPath) || strings.ContainsRune(mediaPath, 0) {
			return executionResult{NeedsReview: true, ReviewErrorCode: "media_server_paths_invalid", ReviewMessage: "媒体路径不是有效的服务器本地绝对路径"}, nil
		}
	}
	verifyCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	if fleet, ok := e.mediaServer.(interface {
		WithIndexTargets([]string, func([]mediaserver.IndexTarget) error) error
	}); ok {
		var result executionResult
		err := fleet.WithIndexTargets(input.Paths, func(targets []mediaserver.IndexTarget) error {
			result = refreshMediaServerTargets(verifyCtx, input.Paths, targets)
			return nil
		})
		return result, err
	}
	verified, review, err := verifyMediaServerPaths(verifyCtx, e.mediaServer, input.Paths)
	if err != nil {
		return executionResult{}, err
	}
	return mediaServerRefreshResult(verified, review), nil
}

func refreshMediaServerTargets(ctx context.Context, paths []string, targets []mediaserver.IndexTarget) executionResult {
	covered := make(map[string]struct{}, len(paths))
	for _, target := range targets {
		for _, path := range target.Paths {
			covered[path] = struct{}{}
		}
	}
	for _, path := range paths {
		if _, ok := covered[path]; !ok {
			return mediaServerRefreshResult(0, "部分归档路径未匹配已启用的媒体服务器，请检查各实例的路径映射")
		}
	}

	type outcome struct {
		verified int
		review   string
	}
	outcomes := make([]outcome, len(targets))
	var group sync.WaitGroup
	for i, target := range targets {
		group.Go(func() {
			verified, review, err := verifyMediaServerPaths(ctx, target.Indexer, target.Paths)
			if err != nil {
				review = err.Error()
			}
			outcomes[i] = outcome{verified: verified, review: review}
		})
	}
	group.Wait()
	verified := 0
	var reviews []string
	for i, outcome := range outcomes {
		verified += outcome.verified
		if outcome.review != "" {
			reviews = append(reviews, targets[i].Name+"："+outcome.review)
		}
	}
	return mediaServerRefreshResult(verified, strings.Join(reviews, "。"))
}

func mediaServerRefreshResult(verified int, review string) executionResult {
	result := executionResult{JSON: mustJSON(map[string]int{"verified": verified})}
	if review != "" {
		result.NeedsReview = true
		result.ReviewErrorCode = "media_server_confirmation_required"
		result.ReviewMessage = review
	}
	return result
}

func verifyMediaServerPaths(ctx context.Context, indexer mediaserver.FileIndexer, paths []string) (int, string, error) {
	verified := 0
	refresher, _ := indexer.(interface {
		RefreshPath(context.Context, string) (bool, error)
	})
	refreshedDirectories := make(map[string]bool)
	for _, mediaPath := range paths {
		if err := indexer.NotifyPathUpdated(ctx, mediaPath, mediaserver.ChangeCreated); err != nil {
			return verified, "", fmt.Errorf("媒体服务器路径通知失败: %w", err)
		}
		directory := filepath.Dir(mediaPath)
		for attempt := 0; ; attempt++ {
			item, err := indexer.FindByPath(ctx, mediaPath)
			if err != nil {
				return verified, "媒体服务器未能完成精确路径核对，请检查路径映射、连接和媒体库状态", nil
			}
			if item != nil {
				if strings.TrimSpace(item.ID) == "" {
					return verified, "媒体服务器返回的精确路径条目缺少 ID，需要人工检查", nil
				}
				verified++
				break
			}
			if refresher != nil && attempt == 0 {
				if _, tried := refreshedDirectories[directory]; !tried {
					started, err := refresher.RefreshPath(ctx, directory)
					if err != nil {
						return verified, "媒体服务器无法刷新作品目录，请检查路径映射、媒体库位置和 API Key 权限", nil
					}
					refreshedDirectories[directory] = started
					if started {
						continue
					}
				}
			}
			if attempt >= 4 && !refreshedDirectories[directory] {
				return verified, "媒体服务器已接受路径通知，但没有找到完全相同路径的条目，请检查路径映射和扫描状态", nil
			}
			select {
			case <-ctx.Done():
				return verified, "媒体服务器尚未完成路径核对，请检查路径映射和扫描状态后重试", nil
			case <-time.After(2 * time.Second):
			}
		}
	}
	return verified, "", nil
}
