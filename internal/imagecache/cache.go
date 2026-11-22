// Package imagecache provides one server-side, two-tier cache for remote images.
package imagecache

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"avda/internal/domain"
	"avda/internal/files"
)

const (
	DefaultFreshFor        = 24 * time.Hour
	DefaultMemoryRetention = 60 * time.Minute
	DefaultDiskRetention   = 30 * 24 * time.Hour
	DefaultMemoryMaxBytes  = 256 << 20
	DefaultDiskMaxBytes    = 2 << 30
	MaxEntryBytes          = 12 << 20
	DefaultConcurrentFetch = 8
	RefreshRetryDelay      = 2 * time.Minute
	SweepInterval          = 5 * time.Minute
	diskMagic              = "AVDAIMG1\n"
)

// Policy can be changed while AVDA is running. The on-disk cache directory is
// selected at startup and remains stable across service restarts.
type Policy struct {
	MemoryEnabled     bool          `json:"memory_enabled"`
	DiskEnabled       bool          `json:"disk_enabled"`
	MemoryMaxBytes    int64         `json:"memory_max_bytes"`
	DiskMaxBytes      int64         `json:"disk_max_bytes"`
	FreshFor          time.Duration `json:"fresh_for"`
	MemoryRetention   time.Duration `json:"memory_retention"`
	DiskRetention     time.Duration `json:"disk_retention"`
	ConcurrentFetches int           `json:"concurrent_fetches"`
	StaleOnError      bool          `json:"stale_on_error"`
}

func DefaultPolicy() Policy {
	return Policy{MemoryEnabled: true, DiskEnabled: true, MemoryMaxBytes: DefaultMemoryMaxBytes,
		DiskMaxBytes: DefaultDiskMaxBytes, FreshFor: DefaultFreshFor, MemoryRetention: DefaultMemoryRetention,
		DiskRetention: DefaultDiskRetention, ConcurrentFetches: DefaultConcurrentFetch, StaleOnError: true}
}

func PolicyFromSettings(settings domain.ImageCacheSettings) Policy {
	d := DefaultPolicy()
	if settings.MemoryMaxMiB <= 0 {
		settings.MemoryMaxMiB = int(d.MemoryMaxBytes >> 20)
	}
	if settings.DiskMaxGiB <= 0 {
		settings.DiskMaxGiB = int(d.DiskMaxBytes >> 30)
	}
	if settings.RefreshMinutes <= 0 {
		settings.RefreshMinutes = int(d.FreshFor / time.Minute)
	}
	if settings.MemoryIdleMinutes <= 0 {
		settings.MemoryIdleMinutes = int(d.MemoryRetention / time.Minute)
	}
	if settings.DiskIdleDays <= 0 {
		settings.DiskIdleDays = int(d.DiskRetention / (24 * time.Hour))
	}
	if settings.ConcurrentFetches <= 0 {
		settings.ConcurrentFetches = d.ConcurrentFetches
	}
	return Policy{
		MemoryEnabled: settings.MemoryEnabled, DiskEnabled: settings.DiskEnabled,
		MemoryMaxBytes: int64(settings.MemoryMaxMiB) << 20, DiskMaxBytes: int64(settings.DiskMaxGiB) << 30,
		FreshFor:          time.Duration(settings.RefreshMinutes) * time.Minute,
		MemoryRetention:   time.Duration(settings.MemoryIdleMinutes) * time.Minute,
		DiskRetention:     time.Duration(settings.DiskIdleDays) * 24 * time.Hour,
		ConcurrentFetches: settings.ConcurrentFetches, StaleOnError: settings.StaleOnError,
	}
}

type FetchFunc func(context.Context) (files.MediaPreview, error)

type entry struct {
	preview    files.MediaPreview
	cachedAt   time.Time
	lastAccess time.Time
	retryAfter time.Time
}

type Cache struct {
	mu            sync.Mutex
	keyLocks      [64]sync.Mutex
	entries       map[string]entry
	bytes         int64
	hits          uint64
	misses        uint64
	evicted       uint64
	lastGC        time.Time
	activeFetches int
	fetchChanged  chan struct{}
	diskDir       string
	policy        Policy
	diskEntries   int
	diskBytes     int64
}

type Stats struct {
	Entries           int    `json:"entries"`
	Bytes             int64  `json:"bytes"`
	MaxBytes          int64  `json:"max_bytes"`
	MemoryEntries     int    `json:"memory_entries"`
	MemoryBytes       int64  `json:"memory_bytes"`
	MemoryMaxBytes    int64  `json:"memory_max_bytes"`
	DiskEntries       int    `json:"disk_entries"`
	DiskBytes         int64  `json:"disk_bytes"`
	DiskMaxBytes      int64  `json:"disk_max_bytes"`
	MemoryEnabled     bool   `json:"memory_enabled"`
	DiskEnabled       bool   `json:"disk_enabled"`
	FreshFor          string `json:"fresh_for"`
	MemoryRetention   string `json:"memory_retention"`
	DiskRetention     string `json:"disk_retention"`
	ConcurrentFetches int    `json:"concurrent_fetches"`
	StaleOnError      bool   `json:"stale_on_error"`
	Hits              uint64 `json:"hits"`
	Misses            uint64 `json:"misses"`
	Evicted           uint64 `json:"evicted"`
	LastGCAt          string `json:"last_gc_at,omitempty"`
}

type GCResult struct {
	BeforeEntries int    `json:"before_entries"`
	AfterEntries  int    `json:"after_entries"`
	BeforeBytes   int64  `json:"before_bytes"`
	AfterBytes    int64  `json:"after_bytes"`
	Removed       int    `json:"removed"`
	RemovedBytes  int64  `json:"removed_bytes"`
	DiskRemoved   int    `json:"disk_removed"`
	DiskBytes     int64  `json:"disk_bytes"`
	CompletedAt   string `json:"completed_at"`
}

func New() *Cache { return newCache("") }

func NewPersistent(directory string) (*Cache, error) {
	directory = strings.TrimSpace(directory)
	if directory == "" {
		return nil, errors.New("image cache directory is required")
	}
	if err := os.MkdirAll(directory, 0700); err != nil {
		return nil, fmt.Errorf("create image cache directory: %w", err)
	}
	if err := os.Chmod(directory, 0700); err != nil {
		return nil, fmt.Errorf("secure image cache directory: %w", err)
	}
	c := newCache(directory)
	if err := c.scanDisk(); err != nil {
		return nil, err
	}
	return c, nil
}

func newCache(directory string) *Cache {
	policy := DefaultPolicy()
	if directory == "" {
		policy.DiskEnabled = false
	}
	return &Cache{entries: make(map[string]entry), fetchChanged: make(chan struct{}), diskDir: directory, policy: policy}
}

func (c *Cache) Configure(policy Policy) {
	if c == nil {
		return
	}
	policy = normalizePolicy(policy)
	c.mu.Lock()
	previous := c.policy
	c.policy = policy
	c.signalFetchWaitersLocked()
	if previous.MemoryEnabled && !policy.MemoryEnabled {
		c.entries = make(map[string]entry)
		c.bytes = 0
	}
	c.mu.Unlock()
	if previous.DiskEnabled && !policy.DiskEnabled && c.diskDir != "" {
		removed, freed, _, _ := collectDisk(c.diskDir, time.Now(), 0, 0)
		c.mu.Lock()
		c.diskEntries, c.diskBytes = 0, 0
		c.evicted += uint64(removed)
		c.mu.Unlock()
		if removed > 0 {
			log.Printf("external image disk cache disabled: removed=%d bytes=%d", removed, freed)
		}
	}
	c.Collect(time.Now())
}

func normalizePolicy(p Policy) Policy {
	d := DefaultPolicy()
	if p.MemoryMaxBytes <= 0 {
		p.MemoryMaxBytes = d.MemoryMaxBytes
	}
	if p.DiskMaxBytes <= 0 {
		p.DiskMaxBytes = d.DiskMaxBytes
	}
	if p.FreshFor <= 0 {
		p.FreshFor = d.FreshFor
	}
	if p.MemoryRetention <= 0 {
		p.MemoryRetention = d.MemoryRetention
	}
	if p.DiskRetention <= 0 {
		p.DiskRetention = d.DiskRetention
	}
	if p.ConcurrentFetches <= 0 {
		p.ConcurrentFetches = d.ConcurrentFetches
	}
	return p
}

func (c *Cache) ReadRemoteImage(ctx context.Context, rawURL string) (files.MediaPreview, error) {
	if err := files.ValidateRemoteImageURL(rawURL); err != nil {
		return files.MediaPreview{}, err
	}
	return c.Get(ctx, "remote-image:"+rawURL, func(fetchCtx context.Context) (files.MediaPreview, error) {
		return files.ReadRemoteImagePreview(fetchCtx, rawURL)
	})
}

func (c *Cache) Get(ctx context.Context, key string, fetch FetchFunc) (files.MediaPreview, error) {
	if c == nil || fetch == nil || len(key) == 0 || len(key) > 16384 {
		if fetch == nil {
			return files.MediaPreview{}, errors.New("image fetcher unavailable")
		}
		return fetch(ctx)
	}
	hash := cacheKey(key)
	lock := &c.keyLocks[lockIndex(hash)]
	lock.Lock()
	defer lock.Unlock()

	c.mu.Lock()
	policy := c.policy
	cached, found := c.entries[hash]
	if !policy.MemoryEnabled {
		found = false
	}
	if found {
		cached.lastAccess = time.Now()
		c.entries[hash] = cached
	}
	c.mu.Unlock()
	if !found && policy.DiskEnabled && c.diskDir != "" {
		cached, found = c.readDisk(hash)
		if found && policy.MemoryEnabled {
			c.rememberMemory(hash, cached)
		}
	}
	if !policy.MemoryEnabled && !policy.DiskEnabled {
		return c.fetch(ctx, policy.ConcurrentFetches, fetch)
	}
	if found {
		now := time.Now()
		if now.Sub(cached.cachedAt) < policy.FreshFor {
			c.recordHit()
			return clonePreview(cached.preview), nil
		}
		if now.Before(cached.retryAfter) {
			c.recordHit()
			return clonePreview(cached.preview), nil
		}
		c.recordMiss()
		fresh, err := c.fetch(ctx, policy.ConcurrentFetches, fetch)
		if err != nil {
			if ctx.Err() != nil {
				return files.MediaPreview{}, err
			}
			if policy.StaleOnError {
				cached.retryAfter = time.Now().Add(RefreshRetryDelay)
				c.remember(hash, cached, policy)
				c.recordHit()
				return clonePreview(cached.preview), nil
			}
			return files.MediaPreview{}, err
		}
		c.remember(hash, entry{preview: fresh, cachedAt: now, lastAccess: now}, policy)
		return clonePreview(fresh), nil
	}
	c.recordMiss()
	fresh, err := c.fetch(ctx, policy.ConcurrentFetches, fetch)
	if err != nil {
		return files.MediaPreview{}, err
	}
	now := time.Now()
	c.remember(hash, entry{preview: fresh, cachedAt: now, lastAccess: now}, policy)
	return clonePreview(fresh), nil
}

func (c *Cache) fetch(ctx context.Context, capacity int, fetch FetchFunc) (files.MediaPreview, error) {
	for {
		c.mu.Lock()
		if c.activeFetches < capacity {
			c.activeFetches++
			c.mu.Unlock()
			defer func() {
				c.mu.Lock()
				c.activeFetches--
				c.signalFetchWaitersLocked()
				c.mu.Unlock()
			}()
			return fetch(ctx)
		}
		changed := c.fetchChanged
		c.mu.Unlock()
		select {
		case <-changed:
		case <-ctx.Done():
			return files.MediaPreview{}, ctx.Err()
		}
	}
}

func (c *Cache) signalFetchWaitersLocked() {
	close(c.fetchChanged)
	c.fetchChanged = make(chan struct{})
}

func (c *Cache) remember(hash string, value entry, policy Policy) {
	if len(value.preview.Data) == 0 || int64(len(value.preview.Data)) > MaxEntryBytes || !validImageContentType(value.preview.ContentType) {
		return
	}
	value.preview = clonePreview(value.preview)
	if policy.DiskEnabled && c.diskDir != "" {
		if err := c.writeDisk(hash, value); err != nil {
			log.Printf("external image disk cache write failed: %v", err)
		}
	}
	if policy.MemoryEnabled {
		c.rememberMemory(hash, value)
	}
}

func (c *Cache) rememberMemory(hash string, value entry) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if previous, ok := c.entries[hash]; ok {
		c.bytes -= int64(len(previous.preview.Data))
	}
	for c.bytes+int64(len(value.preview.Data)) > c.policy.MemoryMaxBytes {
		if !c.evictOldestLocked(hash) {
			return
		}
	}
	c.entries[hash] = value
	c.bytes += int64(len(value.preview.Data))
}

func (c *Cache) evictOldestLocked(except string) bool {
	var oldestKey string
	var oldest time.Time
	for key, value := range c.entries {
		if key == except {
			continue
		}
		if oldestKey == "" || value.lastAccess.Before(oldest) {
			oldestKey, oldest = key, value.lastAccess
		}
	}
	if oldestKey == "" {
		return false
	}
	value := c.entries[oldestKey]
	c.bytes -= int64(len(value.preview.Data))
	delete(c.entries, oldestKey)
	c.evicted++
	return true
}

func (c *Cache) readDisk(hash string) (entry, bool) {
	file := c.diskPath(hash)
	f, err := os.Open(file)
	if err != nil {
		return entry{}, false
	}
	defer f.Close()
	r := bufio.NewReader(f)
	magic, err := r.ReadString('\n')
	if err != nil || magic != diskMagic {
		_ = os.Remove(file)
		return entry{}, false
	}
	contentType, err := r.ReadString('\n')
	if err != nil {
		_ = os.Remove(file)
		return entry{}, false
	}
	contentType = strings.TrimSpace(contentType)
	if !validImageContentType(contentType) {
		_ = os.Remove(file)
		return entry{}, false
	}
	stamp, err := r.ReadString('\n')
	if err != nil {
		_ = os.Remove(file)
		return entry{}, false
	}
	cachedAt, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(stamp))
	if err != nil {
		_ = os.Remove(file)
		return entry{}, false
	}
	data, err := io.ReadAll(io.LimitReader(r, MaxEntryBytes+1))
	if err != nil || len(data) == 0 || int64(len(data)) > MaxEntryBytes {
		_ = os.Remove(file)
		return entry{}, false
	}
	now := time.Now()
	_ = os.Chtimes(file, now, now)
	c.mu.Lock()
	c.mu.Unlock()
	return entry{preview: files.MediaPreview{Data: data, ContentType: contentType}, cachedAt: cachedAt, lastAccess: now}, true
}

func (c *Cache) writeDisk(hash string, value entry) error {
	if c.diskDir == "" {
		return nil
	}
	if err := os.MkdirAll(c.diskDir, 0700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(c.diskDir, ".image-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err = tmp.Chmod(0600); err == nil {
		_, err = fmt.Fprintf(tmp, "%s%s\n%s\n", diskMagic, value.preview.ContentType, value.cachedAt.UTC().Format(time.RFC3339Nano))
	}
	if err == nil {
		_, err = tmp.Write(value.preview.Data)
	}
	if err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	target := c.diskPath(hash)
	oldInfo, oldErr := os.Stat(target)
	if err = os.Rename(tmpName, target); err != nil {
		return err
	}
	if err = os.Chtimes(c.diskPath(hash), value.lastAccess, value.lastAccess); err != nil {
		return err
	}
	c.mu.Lock()
	if oldErr != nil {
		c.diskEntries++
	} else {
		c.diskBytes -= oldInfo.Size()
	}
	if info, statErr := os.Stat(target); statErr == nil {
		c.diskBytes += info.Size()
	}
	c.mu.Unlock()
	return nil
}

func (c *Cache) scanDisk() error {
	items, err := os.ReadDir(c.diskDir)
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, item := range items {
		if item.IsDir() || !strings.HasSuffix(item.Name(), ".img") {
			continue
		}
		info, statErr := item.Info()
		if statErr != nil {
			continue
		}
		c.diskEntries++
		c.diskBytes += info.Size()
	}
	return nil
}

func (c *Cache) diskPath(hash string) string { return filepath.Join(c.diskDir, hash+".img") }

func (c *Cache) Collect(now time.Time) GCResult {
	if c == nil {
		return GCResult{CompletedAt: now.UTC().Format(time.RFC3339Nano)}
	}
	if now.IsZero() {
		now = time.Now()
	}
	c.mu.Lock()
	policy := c.policy
	result := GCResult{BeforeEntries: len(c.entries) + c.diskEntries, BeforeBytes: c.bytes + c.diskBytes}
	for key, value := range c.entries {
		if now.Sub(value.lastAccess) >= policy.MemoryRetention {
			c.bytes -= int64(len(value.preview.Data))
			result.Removed++
			result.RemovedBytes += int64(len(value.preview.Data))
			delete(c.entries, key)
		}
	}
	if c.bytes > policy.MemoryMaxBytes {
		keys := make([]string, 0, len(c.entries))
		for key := range c.entries {
			keys = append(keys, key)
		}
		sort.Slice(keys, func(i, j int) bool { return c.entries[keys[i]].lastAccess.Before(c.entries[keys[j]].lastAccess) })
		for _, key := range keys {
			if c.bytes <= policy.MemoryMaxBytes {
				break
			}
			value := c.entries[key]
			c.bytes -= int64(len(value.preview.Data))
			result.Removed++
			result.RemovedBytes += int64(len(value.preview.Data))
			delete(c.entries, key)
		}
	}
	if policy.DiskEnabled && c.diskDir != "" {
		removed, freed, afterEntries, afterBytes := collectDisk(c.diskDir, now, policy.DiskRetention, policy.DiskMaxBytes)
		result.DiskRemoved, result.DiskBytes = removed, freed
		c.diskEntries, c.diskBytes = afterEntries, afterBytes
		result.Removed += removed
		result.RemovedBytes += freed
	}
	c.evicted += uint64(result.Removed)
	c.lastGC = now
	result.AfterEntries, result.AfterBytes, result.CompletedAt = len(c.entries)+c.diskEntries, c.bytes+c.diskBytes, now.UTC().Format(time.RFC3339Nano)
	c.mu.Unlock()
	return result
}

func collectDisk(directory string, now time.Time, retention time.Duration, maxBytes int64) (int, int64, int, int64) {
	items, err := os.ReadDir(directory)
	if err != nil {
		return 0, 0, 0, 0
	}
	type diskItem struct {
		path string
		mod  time.Time
		size int64
	}
	filesOnDisk := make([]diskItem, 0, len(items))
	var total int64
	for _, item := range items {
		if item.IsDir() || !strings.HasSuffix(item.Name(), ".img") {
			continue
		}
		path := filepath.Join(directory, item.Name())
		info, statErr := item.Info()
		if statErr != nil {
			continue
		}
		filesOnDisk = append(filesOnDisk, diskItem{path: path, mod: info.ModTime(), size: info.Size()})
		total += info.Size()
	}
	sort.Slice(filesOnDisk, func(i, j int) bool { return filesOnDisk[i].mod.Before(filesOnDisk[j].mod) })
	removed := 0
	var freed int64
	for _, item := range filesOnDisk {
		if now.Sub(item.mod) < retention && total <= maxBytes {
			continue
		}
		if os.Remove(item.path) == nil {
			total -= item.size
			freed += item.size
			removed++
		}
	}
	return removed, freed, len(filesOnDisk) - removed, total
}

func (c *Cache) Clear() GCResult {
	if c == nil {
		return GCResult{}
	}
	now := time.Now()
	c.mu.Lock()
	result := GCResult{BeforeEntries: len(c.entries) + c.diskEntries, BeforeBytes: c.bytes + c.diskBytes, Removed: len(c.entries), RemovedBytes: c.bytes, CompletedAt: now.UTC().Format(time.RFC3339Nano)}
	if c.diskDir != "" {
		result.DiskRemoved, result.DiskBytes, _, _ = collectDisk(c.diskDir, now, 0, 0)
		result.Removed += result.DiskRemoved
		result.RemovedBytes += result.DiskBytes
	}
	c.entries = make(map[string]entry)
	c.bytes = 0
	c.diskEntries, c.diskBytes = 0, 0
	c.evicted += uint64(result.Removed)
	c.lastGC = now
	result.AfterEntries, result.AfterBytes = 0, 0
	c.mu.Unlock()
	return result
}

func (c *Cache) Stats() Stats {
	if c == nil {
		p := DefaultPolicy()
		return statsFor(p, 0, 0, 0, 0, 0, 0, 0, time.Time{})
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return statsFor(c.policy, len(c.entries), c.bytes, c.diskEntries, c.diskBytes, c.hits, c.misses, c.evicted, c.lastGC)
}

func statsFor(p Policy, memEntries int, memBytes int64, diskEntries int, diskBytes int64, hits, misses, evicted uint64, lastGC time.Time) Stats {
	last := ""
	if !lastGC.IsZero() {
		last = lastGC.UTC().Format(time.RFC3339Nano)
	}
	return Stats{Entries: memEntries + diskEntries, Bytes: memBytes + diskBytes, MaxBytes: p.MemoryMaxBytes + p.DiskMaxBytes,
		MemoryEntries: memEntries, MemoryBytes: memBytes, MemoryMaxBytes: p.MemoryMaxBytes, DiskEntries: diskEntries,
		DiskBytes: diskBytes, DiskMaxBytes: p.DiskMaxBytes, MemoryEnabled: p.MemoryEnabled, DiskEnabled: p.DiskEnabled,
		FreshFor: p.FreshFor.String(), MemoryRetention: p.MemoryRetention.String(), DiskRetention: p.DiskRetention.String(),
		ConcurrentFetches: p.ConcurrentFetches, StaleOnError: p.StaleOnError, Hits: hits, Misses: misses, Evicted: evicted, LastGCAt: last}
}

func (c *Cache) recordHit()  { c.mu.Lock(); c.hits++; c.mu.Unlock() }
func (c *Cache) recordMiss() { c.mu.Lock(); c.misses++; c.mu.Unlock() }

func (c *Cache) Run(ctx context.Context) {
	if c == nil {
		return
	}
	ticker := time.NewTicker(SweepInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			result := c.Collect(now)
			if result.Removed > 0 {
				log.Printf("external image cache GC finished: removed=%d disk_removed=%d bytes=%d entries=%d cache_bytes=%d", result.Removed, result.DiskRemoved, result.RemovedBytes, result.AfterEntries, result.AfterBytes)
			}
		}
	}
}

func cacheKey(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}
func lockIndex(hash string) int {
	if len(hash) < 2 {
		return 0
	}
	value, _ := strconv.ParseUint(hash[:2], 16, 8)
	return int(value) % 64
}
func clonePreview(value files.MediaPreview) files.MediaPreview {
	return files.MediaPreview{Data: append([]byte(nil), value.Data...), ContentType: value.ContentType}
}

func validImageContentType(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "image/jpeg", "image/png", "image/webp", "image/gif":
		return true
	default:
		return false
	}
}
