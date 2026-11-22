package releasewatch

import (
	"errors"
	"net/url"
	"regexp"
	"strings"

	"avda/internal/domain"
)

var prefixPattern = regexp.MustCompile(`^[A-Z][A-Z0-9]{0,19}$`)

func ValidateSubscription(item domain.ReleaseSubscription) error {
	if strings.TrimSpace(item.Name) == "" || len([]rune(strings.TrimSpace(item.Name))) > 80 {
		return errors.New("请填写不超过 80 个字的订阅名称")
	}
	if item.TargetType != "number_prefix" && item.TargetType != "actress" && item.TargetType != "series" {
		return errors.New("订阅类型无效")
	}
	if item.TargetType == "number_prefix" && !prefixPattern.MatchString(strings.ToUpper(strings.TrimSpace(item.TargetValue))) {
		return errors.New("番号前缀需为字母和数字，例如 SNOS")
	}
	if strings.TrimSpace(item.TargetValue) == "" || len([]rune(item.TargetValue)) > 200 {
		return errors.New("请填写订阅对象或来源页面标识")
	}
	if item.IntervalMinutes < 15 || item.IntervalMinutes > 10080 {
		return errors.New("检查频率需在 15 分钟至 7 天之间")
	}
	if len(item.Sources) == 0 || len(item.Sources) > 8 {
		return errors.New("至少添加一个来源，最多可添加 8 个来源")
	}
	if item.JavDBAddMode != "" && item.JavDBAddMode != "off" && item.JavDBAddMode != "manual" && item.JavDBAddMode != "automatic" {
		return errors.New("JavDB 加入清单方式无效")
	}
	if item.JavDBAddMode != "" && item.JavDBAddMode != "off" && strings.TrimSpace(item.JavDBListID) == "" {
		return errors.New("启用 JavDB 加入清单时，请先选择目标清单")
	}
	seen := map[string]bool{}
	for _, source := range item.Sources {
		if !source.Enabled {
			continue
		}
		if source.ID == "" || len(source.ID) > 80 || seen[source.ID] {
			return errors.New("来源标识无效或重复")
		}
		seen[source.ID] = true
		if err := validateExternalURL(source.PageURL); err != nil {
			return errors.New("请填写有效的源站页面链接")
		}
		if source.Provider != "javdb" && source.Provider != "javbus" && source.Provider != "javlibrary" {
			return errors.New("来源站点无效")
		}
		if !knownDirectHost(source.Provider, source.PageURL) {
			return errors.New("源站页面链接域名与所选站点不匹配")
		}
		switch source.Kind {
		case "rsshub":
			if err := validateExternalURL(source.FeedURL); err != nil {
				return errors.New("请填写有效的 RSSHub feed 地址")
			}
			if source.Provider != "javdb" && source.Provider != "javbus" && source.Provider != "javlibrary" {
				return errors.New("RSSHub 来源需要指定 JavDB、JavBus 或 JavLibrary")
			}
		case "direct":
			if !knownDirectHost(source.Provider, source.PageURL) {
				return errors.New("直连来源页面域名与所选站点不匹配")
			}
		default:
			return errors.New("来源方式需选择 RSSHub 或直连来源")
		}
	}
	if !item.Enabled {
		return nil
	}
	if len(seen) == 0 {
		return errors.New("启用的订阅至少需要一个启用来源")
	}
	return nil
}

func validateExternalURL(raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u == nil || u.Host == "" || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") {
		return errors.New("invalid URL")
	}
	return nil
}

func knownDirectHost(provider, raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u == nil {
		return false
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	switch provider {
	case "javdb":
		return host == "javdb.com" || strings.HasSuffix(host, ".javdb.com")
	case "javbus":
		return host == "javbus.com" || strings.HasSuffix(host, ".javbus.com")
	case "javlibrary":
		return host == "javlibrary.com" || strings.HasSuffix(host, ".javlibrary.com")
	default:
		return false
	}
}
