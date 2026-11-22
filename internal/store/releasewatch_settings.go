package store

import (
	"errors"
	"strings"

	"avda/internal/domain"
)

func DefaultReleaseWatchSettings() domain.ReleaseWatchSettings {
	return domain.ReleaseWatchSettings{
		DefaultAddAction:   "avda",
		DefaultAVDAListID:  "watch-later",
		BlacklistKeywords:  []string{},
		BlacklistNumbers:   []string{},
		BlacklistActresses: []string{},
	}
}

func NormalizeReleaseWatchSettings(value domain.ReleaseWatchSettings) domain.ReleaseWatchSettings {
	defaults := DefaultReleaseWatchSettings()
	value.DefaultAddAction = strings.ToLower(strings.TrimSpace(value.DefaultAddAction))
	if value.DefaultAddAction == "" {
		value.DefaultAddAction = defaults.DefaultAddAction
	}
	value.DefaultAVDAListID = strings.TrimSpace(value.DefaultAVDAListID)
	if value.DefaultAVDAListID == "" {
		value.DefaultAVDAListID = defaults.DefaultAVDAListID
	}
	value.DefaultJavDBListID = strings.TrimSpace(value.DefaultJavDBListID)
	value.BlacklistKeywords = normalizeReleaseBlacklist(value.BlacklistKeywords)
	value.BlacklistNumbers = normalizeReleaseBlacklist(value.BlacklistNumbers)
	value.BlacklistActresses = normalizeReleaseBlacklist(value.BlacklistActresses)
	return value
}

func ValidateReleaseWatchSettings(value domain.ReleaseWatchSettings) error {
	if value.DefaultAddAction != "avda" && value.DefaultAddAction != "javdb" && value.DefaultAddAction != "javlibrary" {
		return errors.New("追更中心默认加入行为无效")
	}
	if len(value.DefaultAVDAListID) > 128 || len(value.DefaultJavDBListID) > 128 {
		return errors.New("追更中心默认清单 ID 不能超过 128 个字符")
	}
	if strings.ContainsAny(value.DefaultAVDAListID+value.DefaultJavDBListID, "\r\n\x00") {
		return errors.New("追更中心清单 ID 无效")
	}
	for _, ruleSet := range [][]string{value.BlacklistKeywords, value.BlacklistNumbers, value.BlacklistActresses} {
		if len(ruleSet) > 500 {
			return errors.New("每类追更黑名单最多保存 500 条")
		}
		for _, rule := range ruleSet {
			if len(rule) > 200 || strings.ContainsAny(rule, "\r\n\x00") {
				return errors.New("追更黑名单规则不能超过 200 个字符")
			}
		}
	}
	return nil
}

func normalizeReleaseBlacklist(rules []string) []string {
	clean := make([]string, 0, len(rules))
	seen := make(map[string]struct{}, len(rules))
	for _, rule := range rules {
		rule = strings.TrimSpace(rule)
		key := strings.ToLower(rule)
		if rule == "" {
			continue
		}
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		clean = append(clean, rule)
	}
	return clean
}
