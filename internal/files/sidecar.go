package files

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

const maxSidecarBytes = 4 << 20

var ErrSidecarExists = errors.New("目标字幕已存在且内容不同，拒绝覆盖")

type SidecarReceipt struct {
	Root           string `json:"root"`
	VideoPath      string `json:"video_path"`
	SubtitlePath   string `json:"subtitle_path"`
	Language       string `json:"language"`
	Size           int64  `json:"size"`
	SHA256         string `json:"sha256"`
	AlreadyPresent bool   `json:"already_present,omitempty"`
}

// ValidateVideoPath confirms a relative regular video file beneath one of the
// configured AVDA roots. It rejects symlinks at every path component.
func ValidateVideoPath(cfg Config, rootKind, relative string) error {
	root, err := configuredRoot(cfg, rootKind)
	if err != nil {
		return err
	}
	clean, err := safeVideoRelative(relative)
	if err != nil {
		return err
	}
	root, err = rootPath(root)
	if err != nil {
		return errors.New("所选媒体目录不可用")
	}
	rootFile, err := openRoot(root)
	if err != nil {
		return errors.New("所选媒体目录不可用")
	}
	defer rootFile.Close()
	video, err := openBeneath(rootFile, clean, false)
	if err != nil {
		return errors.New("视频不存在、路径不安全或无法读取")
	}
	defer video.Close()
	info, err := video.Stat()
	if err != nil || !info.Mode().IsRegular() || classify(filepath.Ext(clean)) != "video" {
		return errors.New("请提供所选目录中的视频文件相对路径")
	}
	return nil
}

// WriteSubtitleSidecar publishes a complete SRT beside a video without
// replacing existing files. Directory descriptors and no-follow opens prevent
// a path or symlink swap from redirecting the write outside the chosen root.
func WriteSubtitleSidecar(ctx context.Context, cfg Config, rootKind, relative, language, operationID string, content []byte) (SidecarReceipt, error) {
	var receipt SidecarReceipt
	if ctx == nil {
		ctx = context.Background()
	}
	if operationID == "" || len(operationID) > 256 || strings.ContainsRune(operationID, 0) {
		return receipt, errors.New("字幕操作编号无效")
	}
	if len(content) == 0 || len(content) > maxSidecarBytes {
		return receipt, errors.New("字幕文件为空或超过大小限制")
	}
	suffix := ""
	switch language {
	case "zh-CN":
		suffix = ".zh-CN.srt"
	case "zh-TW":
		suffix = ".zh-TW.srt"
	case "zh":
		suffix = ".zh.srt"
	default:
		return receipt, errors.New("字幕语言不受支持")
	}
	root, err := configuredRoot(cfg, rootKind)
	if err != nil {
		return receipt, err
	}
	clean, err := safeVideoRelative(relative)
	if err != nil {
		return receipt, err
	}
	root, err = rootPath(root)
	if err != nil {
		return receipt, errors.New("所选媒体目录不可用")
	}
	fm, _, err := permissions(cfg)
	if err != nil {
		return receipt, err
	}
	rootFile, err := openRoot(root)
	if err != nil {
		return receipt, errors.New("所选媒体目录不可用")
	}
	defer rootFile.Close()
	if err := ctx.Err(); err != nil {
		return receipt, err
	}
	video, err := openBeneath(rootFile, clean, false)
	if err != nil {
		return receipt, errors.New("视频不存在、路径不安全或无法读取")
	}
	info, err := video.Stat()
	video.Close()
	if err != nil || !info.Mode().IsRegular() || classify(filepath.Ext(clean)) != "video" {
		return receipt, errors.New("请提供所选目录中的视频文件相对路径")
	}
	directory := filepath.Dir(clean)
	parent, err := openBeneath(rootFile, directory, true)
	if err != nil {
		return receipt, errors.New("视频所在目录不可用或路径不安全")
	}
	defer parent.Close()
	name := strings.TrimSuffix(filepath.Base(clean), filepath.Ext(clean)) + suffix
	target := filepath.Join(directory, name)
	if !safeRelative(target) {
		return receipt, errors.New("字幕目标路径无效")
	}
	sum := sha256.Sum256(content)
	if present, presentErr := existingSidecar(parent, target, content); presentErr != nil {
		return receipt, presentErr
	} else if present {
		return SidecarReceipt{Root: rootKind, VideoPath: filepath.ToSlash(clean), SubtitlePath: filepath.ToSlash(target), Language: language, Size: int64(len(content)), SHA256: hex.EncodeToString(sum[:]), AlreadyPresent: true}, nil
	}
	if err := ctx.Err(); err != nil {
		return receipt, err
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return receipt, errors.New("无法准备字幕暂存文件")
	}
	tempName := fmt.Sprintf(".avda-subtitle-%x.tmp", nonce[:])
	fd, err := unix.Openat(int(parent.Fd()), tempName, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_CLOEXEC|unix.O_NOFOLLOW, uint32(fm.Perm()))
	if err != nil {
		return receipt, errors.New("无法在视频目录创建字幕暂存文件")
	}
	temp := os.NewFile(uintptr(fd), tempName)
	removeTemp := true
	defer func() {
		temp.Close()
		if removeTemp {
			_ = unix.Unlinkat(int(parent.Fd()), tempName, 0)
		}
	}()
	written, err := temp.Write(content)
	if err == nil && written != len(content) {
		err = io.ErrShortWrite
	}
	if err == nil {
		err = owned(temp, cfg, fm)
	}
	if err == nil {
		err = temp.Sync()
	}
	if closeErr := temp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return receipt, errors.New("写入字幕暂存文件失败")
	}
	if err := ctx.Err(); err != nil {
		return receipt, err
	}
	if err := publish(int(parent.Fd()), tempName, int(parent.Fd()), name); err != nil {
		if errors.Is(err, unix.EEXIST) {
			if present, presentErr := existingSidecar(parent, target, content); presentErr == nil && present {
				return SidecarReceipt{Root: rootKind, VideoPath: filepath.ToSlash(clean), SubtitlePath: filepath.ToSlash(target), Language: language, Size: int64(len(content)), SHA256: hex.EncodeToString(sum[:]), AlreadyPresent: true}, nil
			}
			return receipt, ErrSidecarExists
		}
		return receipt, errors.New("发布字幕文件失败")
	}
	removeTemp = false
	if err := parent.Sync(); err != nil {
		return receipt, errors.New("字幕已发布，但目录同步失败；请核对目标文件")
	}
	if err := rootFile.Sync(); err != nil {
		return receipt, errors.New("字幕已发布，但媒体目录同步失败；请核对目标文件")
	}
	return SidecarReceipt{Root: rootKind, VideoPath: filepath.ToSlash(clean), SubtitlePath: filepath.ToSlash(target), Language: language, Size: int64(len(content)), SHA256: hex.EncodeToString(sum[:])}, nil
}

func configuredRoot(cfg Config, rootKind string) (string, error) {
	switch rootKind {
	case "import":
		return configuredImportRoot(cfg, rootKind)
	case "library":
		if cfg.LibraryRoot == "" {
			return "", errors.New("媒体库目录尚未配置")
		}
		return cfg.LibraryRoot, nil
	default:
		if strings.HasPrefix(rootKind, "import:") {
			return configuredImportRoot(cfg, rootKind)
		}
		return "", errors.New("媒体目录类型无效")
	}
}

func safeVideoRelative(relative string) (string, error) {
	if relative == "" || strings.Contains(relative, "\\") || strings.ContainsRune(relative, 0) || filepath.IsAbs(relative) || filepath.VolumeName(relative) != "" {
		return "", errors.New("请提供媒体目录内的视频相对路径")
	}
	clean := filepath.FromSlash(relative)
	if !safeRelative(clean) {
		return "", errors.New("视频路径必须是目录内的相对路径")
	}
	return clean, nil
}

func existingSidecar(parent *os.File, target string, content []byte) (bool, error) {
	existing, err := openBeneath(parent, filepath.Base(target), false)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		return false, ErrSidecarExists
	}
	defer existing.Close()
	info, err := existing.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxSidecarBytes {
		return false, ErrSidecarExists
	}
	data, err := io.ReadAll(io.LimitReader(existing, maxSidecarBytes+1))
	if err != nil || !bytes.Equal(data, content) {
		return false, ErrSidecarExists
	}
	return true, nil
}
