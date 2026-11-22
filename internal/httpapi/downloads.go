package httpapi

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"avda/internal/integrations/aria2"
	"avda/internal/integrations/downloadmonitor"
	"avda/internal/store"
)

const maxDownloadInstances = 16

type downloadInstanceView struct {
	ID               string `json:"id"`
	Name             string `json:"name"`
	RPCURL           string `json:"rpc_url"`
	Enabled          bool   `json:"enabled"`
	SecretConfigured bool   `json:"secret_configured"`
}

type downloadInstanceStatus struct {
	ID         string                     `json:"id"`
	Name       string                     `json:"name"`
	Enabled    bool                       `json:"enabled"`
	Status     string                     `json:"status"`
	CheckedAt  *time.Time                 `json:"checked_at,omitempty"`
	Error      string                     `json:"error,omitempty"`
	Statistics downloadmonitor.Statistics `json:"statistics"`
	Downloads  []downloadmonitor.Download `json:"downloads"`
}

func (s *server) listDownloadInstances(w http.ResponseWriter, _ *http.Request) {
	instances, err := s.store.ListAria2Instances()
	if err != nil {
		fail(w, http.StatusInternalServerError, "aria2_settings_failed", "无法读取 aria2 实例设置")
		return
	}
	write(w, http.StatusOK, map[string]any{
		"instances":              safeDownloadInstances(instances),
		"credential_persistence": len(s.opts.Aria2EncryptionKey) == 32,
	})
}

func (s *server) saveDownloadInstances(w http.ResponseWriter, r *http.Request) {
	if !secureCredentialTransport(r) {
		fail(w, http.StatusUpgradeRequired, "secure_transport_required", "保存 aria2 RPC Token 需要 HTTPS，或在运行 AVDA 的这台机器上通过 localhost 访问。")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	var input struct {
		Instances []struct {
			ID          string `json:"id"`
			Name        string `json:"name"`
			RPCURL      string `json:"rpc_url"`
			Enabled     bool   `json:"enabled"`
			Secret      string `json:"secret,omitempty"`
			ClearSecret bool   `json:"clear_secret,omitempty"`
		} `json:"instances"`
	}
	if !decode(w, r, &input) {
		return
	}
	if input.Instances == nil {
		fail(w, http.StatusBadRequest, "invalid_aria2_instances", "instances 必须是数组；传入空数组才会移除全部实例")
		return
	}
	if len(input.Instances) > maxDownloadInstances {
		fail(w, http.StatusBadRequest, "too_many_aria2_instances", "最多配置 16 个 aria2 实例")
		return
	}
	existing, err := s.store.ListAria2Instances()
	if err != nil {
		fail(w, http.StatusInternalServerError, "aria2_settings_failed", "无法读取 aria2 实例设置")
		return
	}
	byID := make(map[string]store.Aria2Instance, len(existing))
	for _, instance := range existing {
		byID[instance.ID] = instance
	}
	rows := make([]store.Aria2Instance, 0, len(input.Instances))
	seen := make(map[string]struct{}, len(input.Instances))
	for _, item := range input.Instances {
		id := strings.TrimSpace(item.ID)
		if id == "" {
			id, err = newDownloadInstanceID()
			if err != nil {
				fail(w, http.StatusInternalServerError, "aria2_settings_failed", "无法生成 aria2 实例 ID")
				return
			}
		}
		if !validDownloadInstanceID(id) {
			fail(w, http.StatusBadRequest, "invalid_aria2_instance", "aria2 实例 ID 无效")
			return
		}
		if _, ok := seen[id]; ok {
			fail(w, http.StatusBadRequest, "duplicate_aria2_instance", "aria2 实例 ID 重复")
			return
		}
		seen[id] = struct{}{}
		name := strings.TrimSpace(item.Name)
		if name == "" || utf8.RuneCountInString(name) > 64 || hasSearchControl(name) || strings.TrimSpace(item.RPCURL) != item.RPCURL {
			fail(w, http.StatusBadRequest, "invalid_aria2_instance", "实例名称或 RPC 地址无效")
			return
		}
		rpcURL, urlErr := aria2.NormalizeURL(item.RPCURL)
		if urlErr != nil {
			fail(w, http.StatusBadRequest, "invalid_aria2_url", "RPC 地址只允许 HTTP/HTTPS 的 aria2 JSON-RPC 地址，路径限为 /jsonrpc")
			return
		}
		if len(item.Secret) > 4096 || aria2SecretHasControl(item.Secret) || item.ClearSecret && item.Secret != "" {
			fail(w, http.StatusBadRequest, "invalid_aria2_secret", "RPC Token 格式无效")
			return
		}
		row := store.Aria2Instance{ID: id, Name: name, RPCURL: rpcURL, Enabled: item.Enabled, SecretCiphertext: []byte{}}
		previous, hasPrevious := byID[id]
		switch {
		case item.ClearSecret:
			row.SecretCiphertext = []byte{}
		case item.Secret != "":
			if len(s.opts.Aria2EncryptionKey) != 32 {
				fail(w, http.StatusServiceUnavailable, "aria2_credential_persistence_unavailable", "aria2 Token 加密存储当前不可用；请检查服务端密钥文件权限。")
				return
			}
			row.SecretCiphertext, err = aria2.EncryptSecret(id, item.Secret, s.opts.Aria2EncryptionKey)
			if err != nil {
				fail(w, http.StatusBadRequest, "invalid_aria2_secret", "RPC Token 无法加密保存")
				return
			}
		case hasPrevious:
			row.SecretCiphertext = previous.SecretCiphertext
		}
		rows = append(rows, row)
	}
	if err := s.store.SaveAria2Instances(rows); err != nil {
		fail(w, http.StatusInternalServerError, "aria2_settings_failed", "无法保存 aria2 实例设置")
		return
	}
	write(w, http.StatusOK, map[string]any{"instances": safeDownloadInstances(rows), "credential_persistence": len(s.opts.Aria2EncryptionKey) == 32})
}

func (s *server) downloadsSnapshot(w http.ResponseWriter, r *http.Request) {
	instances, err := s.store.ListAria2Instances()
	if err != nil {
		fail(w, http.StatusInternalServerError, "aria2_settings_failed", "无法读取 aria2 实例设置")
		return
	}
	results := make([]downloadInstanceStatus, len(instances))
	var wait sync.WaitGroup
	wait.Add(len(instances))
	for index, instance := range instances {
		index, instance := index, instance
		go func() {
			defer wait.Done()
			result := downloadInstanceStatus{ID: instance.ID, Name: instance.Name, Enabled: instance.Enabled, Status: "disabled", Downloads: []downloadmonitor.Download{}}
			if !instance.Enabled {
				results[index] = result
				return
			}
			secret := ""
			if len(instance.SecretCiphertext) > 0 {
				if len(s.opts.Aria2EncryptionKey) != 32 {
					result.Status = "credential_unavailable"
					result.Error = "aria2 Token 加密存储当前不可用；请检查服务端密钥文件权限。"
					results[index] = result
					return
				}
				var decryptErr error
				secret, decryptErr = aria2.DecryptSecret(instance.ID, instance.SecretCiphertext, s.opts.Aria2EncryptionKey)
				if decryptErr != nil {
					result.Status = "credential_unavailable"
					result.Error = "RPC Token 无法解密，请检查密钥文件"
					results[index] = result
					return
				}
			}
			var monitor downloadmonitor.Adapter
			monitor, adapterErr := aria2.New(instance.RPCURL, secret)
			if adapterErr != nil {
				result.Status = "error"
				result.Error = "RPC 地址无效"
				results[index] = result
				return
			}
			ctx, cancel := context.WithTimeout(r.Context(), 9*time.Second)
			defer cancel()
			snapshot, monitorErr := monitor.Read(ctx)
			checkedAt := time.Now().UTC()
			result.CheckedAt = &checkedAt
			if monitorErr != nil {
				result.Status = aria2Status(monitorErr)
				result.Error = monitorErr.Error()
				results[index] = result
				return
			}
			result.Status = "connected"
			result.Statistics = snapshot.Statistics
			result.Downloads = snapshot.Downloads
			results[index] = result
		}()
	}
	wait.Wait()
	write(w, http.StatusOK, map[string]any{"checked_at": time.Now().UTC(), "instances": results})
}

func safeDownloadInstances(instances []store.Aria2Instance) []downloadInstanceView {
	result := make([]downloadInstanceView, 0, len(instances))
	for _, instance := range instances {
		result = append(result, downloadInstanceView{ID: instance.ID, Name: instance.Name, RPCURL: instance.RPCURL, Enabled: instance.Enabled, SecretConfigured: len(instance.SecretCiphertext) > 0})
	}
	return result
}

func aria2Status(err error) string {
	var integrationError *aria2.Error
	if errors.As(err, &integrationError) {
		switch integrationError.Kind {
		case aria2.ErrorAuthentication:
			return "authentication_required"
		case aria2.ErrorForbidden:
			return "forbidden"
		case aria2.ErrorTimeout:
			return "timeout"
		case aria2.ErrorUnavailable:
			return "unavailable"
		default:
			return "error"
		}
	}
	return "error"
}

func newDownloadInstanceID() (string, error) {
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", err
	}
	return "aria2-" + hex.EncodeToString(random[:]), nil
}

func validDownloadInstanceID(value string) bool {
	if value == "" || len(value) > 64 {
		return false
	}
	for _, char := range value {
		if !(char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z' || char >= '0' && char <= '9' || char == '-' || char == '_') {
			return false
		}
	}
	return true
}

func aria2SecretHasControl(value string) bool {
	for _, char := range value {
		if char < 0x20 || char == 0x7f {
			return true
		}
	}
	return false
}
