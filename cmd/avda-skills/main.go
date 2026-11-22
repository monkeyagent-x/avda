package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"avda/skills"
)

const installerName = "avda-skills"

type managedManifest struct {
	Installer string            `json:"installer"`
	Version   string            `json:"version"`
	Files     map[string]string `json:"files"`
}

type bundledSkill struct {
	Name string
	Data []byte
	Hash string
}

type action struct {
	Agent string
	Scope string
	Base  string
	Name  string
	Skill bundledSkill
	State string
	Info  string
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "avda-skills:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		usage()
		return errors.New("expected install, list, or uninstall")
	}
	command := args[0]
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	agent := flags.String("agent", "both", "target agent: codex, claude-code, or both")
	scope := flags.String("scope", "user", "install scope: user or project")
	projectDir := flags.String("project-dir", "", "project root for project scope; defaults to the current directory")
	apply := flags.Bool("apply", false, "write changes; without this flag the command only previews")
	force := flags.Bool("force", false, "back up and replace modified or unmanaged AVDA skill directories")
	names := flags.String("name", "", "comma-separated AVDA skill names for uninstall")
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return fmt.Errorf("unexpected arguments: %s", strings.Join(flags.Args(), " "))
	}
	if command != "install" && command != "list" && command != "uninstall" {
		usage()
		return fmt.Errorf("unknown command %q", command)
	}
	targetAgents, err := parseAgents(*agent)
	if err != nil {
		return err
	}
	targets, err := destinationBases(targetAgents, *scope, *projectDir)
	if err != nil {
		return err
	}
	switch command {
	case "install":
		return install(targets, *apply, *force)
	case "list":
		return listInstalled(targets)
	case "uninstall":
		return uninstall(targets, splitNames(*names), *apply, *force)
	default:
		return nil
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, `Usage:
  avda-skills install [--agent codex|claude-code|both] [--scope user|project] [--project-dir DIR] [--apply] [--force]
  avda-skills list    [--agent codex|claude-code|both] [--scope user|project] [--project-dir DIR]
  avda-skills uninstall [--agent codex|claude-code|both] [--scope user|project] [--project-dir DIR] [--name SKILL,...] [--apply] [--force]

Install and uninstall preview by default. Add --apply to change files.`)
}

func parseAgents(value string) ([]string, error) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "both", "all":
		return []string{"codex", "claude-code"}, nil
	case "codex":
		return []string{"codex"}, nil
	case "claude-code", "claude":
		return []string{"claude-code"}, nil
	default:
		return nil, fmt.Errorf("unsupported agent %q; use codex, claude-code, or both", value)
	}
}

func destinationBases(agents []string, scope, projectDir string) ([]action, error) {
	scope = strings.ToLower(strings.TrimSpace(scope))
	if scope != "user" && scope != "project" {
		return nil, fmt.Errorf("unsupported scope %q; use user or project", scope)
	}
	var root string
	if scope == "project" {
		if strings.TrimSpace(projectDir) == "" {
			cwd, err := os.Getwd()
			if err != nil {
				return nil, err
			}
			projectDir = cwd
		}
		root, err := filepath.Abs(projectDir)
		if err != nil {
			return nil, err
		}
		info, err := os.Stat(root)
		if err != nil {
			return nil, fmt.Errorf("project directory is unavailable: %w", err)
		}
		if !info.IsDir() {
			return nil, errors.New("project directory must be a directory")
		}
	} else {
		root, _ = os.UserHomeDir()
		if root == "" {
			return nil, errors.New("could not determine user home directory")
		}
	}
	targets := make([]action, 0, len(agents))
	for _, agent := range agents {
		var base string
		switch {
		case scope == "project" && agent == "codex":
			base = filepath.Join(root, ".agents", "skills")
		case scope == "project" && agent == "claude-code":
			base = filepath.Join(root, ".claude", "skills")
		case scope == "user" && agent == "codex":
			base = filepath.Join(root, ".agents", "skills")
		case scope == "user" && agent == "claude-code":
			configDir := strings.TrimSpace(os.Getenv("CLAUDE_CONFIG_DIR"))
			if configDir == "" {
				configDir = filepath.Join(root, ".claude")
			}
			base = filepath.Join(configDir, "skills")
		}
		base, _ = filepath.Abs(base)
		targets = append(targets, action{Agent: agent, Scope: scope, Base: base})
	}
	return targets, nil
}

func loadSkills() ([]bundledSkill, error) {
	paths, err := fs.Glob(skills.Files, "avda-*/SKILL.md")
	if err != nil {
		return nil, err
	}
	items := make([]bundledSkill, 0, len(paths))
	for _, path := range paths {
		parts := strings.Split(path, "/")
		if len(parts) != 2 || !strings.HasPrefix(parts[0], "avda-") {
			return nil, fmt.Errorf("invalid bundled Skill path %q", path)
		}
		data, err := fs.ReadFile(skills.Files, path)
		if err != nil {
			return nil, err
		}
		if !bytes.HasPrefix(data, []byte("---\nname: "+parts[0]+"\n")) || !bytes.Contains(data, []byte("\ndescription: ")) {
			return nil, fmt.Errorf("invalid Skill manifest in %s", path)
		}
		digest := sha256.Sum256(data)
		items = append(items, bundledSkill{Name: parts[0], Data: data, Hash: hex.EncodeToString(digest[:])})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Name < items[j].Name })
	if len(items) == 0 {
		return nil, errors.New("no AVDA Skills are embedded")
	}
	return items, nil
}

func install(targets []action, apply, force bool) error {
	items, err := loadSkills()
	if err != nil {
		return err
	}
	var actions []action
	for _, target := range targets {
		if err := checkBasePath(target.Base); err != nil {
			return err
		}
		for _, skill := range items {
			item := target
			item.Name, item.Skill = skill.Name, skill
			item.State, item.Info = inspectInstall(item.Base, skill)
			if force && (item.State == "modified" || item.State == "unmanaged" || item.State == "invalid-marker") {
				item.State = "replace-with-backup"
			}
			actions = append(actions, item)
		}
	}
	printPlan(actions, "install")
	for _, item := range actions {
		if item.State == "modified" || item.State == "unmanaged" || item.State == "invalid-marker" || item.State == "blocked" {
			return errors.New("install stopped: resolve conflicts or use --force to back up and replace")
		}
	}
	if !apply {
		fmt.Println("Preview only. Add --apply to install; add --force to back up modified or unmanaged skill folders.")
		return nil
	}
	for _, item := range actions {
		if err := applyInstall(item); err != nil {
			return fmt.Errorf("install %s for %s: %w", item.Name, item.Agent, err)
		}
	}
	fmt.Printf("Installed AVDA Skills v%s. Restart the target agent if it does not discover the new Skills.\n", skills.Version)
	return nil
}

func inspectInstall(base string, skill bundledSkill) (string, string) {
	destination := filepath.Join(base, skill.Name)
	info, err := os.Lstat(destination)
	if errors.Is(err, os.ErrNotExist) {
		return "new", ""
	}
	if err != nil {
		return "blocked", err.Error()
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return "blocked", "destination exists and is not a regular directory"
	}
	manifest, err := readManifest(destination)
	if errors.Is(err, os.ErrNotExist) {
		return "unmanaged", "no AVDA installer marker"
	}
	if err != nil || manifest.Installer != installerName || manifest.Files["SKILL.md"] == "" {
		return "invalid-marker", "invalid AVDA installer marker"
	}
	current, err := readRegularFile(filepath.Join(destination, "SKILL.md"))
	if err != nil {
		return "modified", "installed SKILL.md is missing or not a regular file"
	}
	if hashBytes(current) != manifest.Files["SKILL.md"] {
		return "modified", "installed SKILL.md has local edits"
	}
	if manifest.Version != skills.Version || manifest.Files["SKILL.md"] != skill.Hash {
		return "update", ""
	}
	return "current", ""
}

func applyInstall(item action) error {
	if err := os.MkdirAll(item.Base, 0755); err != nil {
		return err
	}
	destination := filepath.Join(item.Base, item.Name)
	backup := ""
	if item.State == "replace-with-backup" {
		var err error
		backup, err = backupDir(item.Base, destination, item.Name)
		if err != nil {
			return err
		}
		fmt.Printf("  backup: %s\n", backup)
	}
	if item.State == "new" || item.State == "replace-with-backup" {
		if err := os.Mkdir(destination, 0755); err != nil {
			if backup != "" {
				_ = os.Rename(backup, destination)
			}
			return err
		}
		if err := writeSkillFiles(destination, item.Skill); err != nil {
			_ = os.RemoveAll(destination)
			if backup != "" {
				_ = os.Rename(backup, destination)
			}
			return err
		}
		return nil
	}
	if err := writeSkillFiles(destination, item.Skill); err != nil {
		return err
	}
	return nil
}

func writeSkillFiles(destination string, skill bundledSkill) error {
	if err := writeAtomic(filepath.Join(destination, "SKILL.md"), skill.Data, 0644); err != nil {
		return err
	}
	manifest := managedManifest{Installer: installerName, Version: skills.Version, Files: map[string]string{"SKILL.md": skill.Hash}}
	data, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomic(filepath.Join(destination, ".avda-managed.json"), append(data, '\n'), 0600)
}

func listInstalled(targets []action) error {
	items, err := loadSkills()
	if err != nil {
		return err
	}
	for _, target := range targets {
		if err := checkBasePath(target.Base); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		for _, skill := range items {
			state, info := inspectInstall(target.Base, skill)
			fmt.Printf("%-12s %-7s %-24s %-9s %s", target.Agent, target.Scope, skill.Name, state, filepath.Join(target.Base, skill.Name))
			if info != "" {
				fmt.Printf(" (%s)", info)
			}
			fmt.Println()
		}
	}
	return nil
}

func uninstall(targets []action, names []string, apply, force bool) error {
	items, err := loadSkills()
	if err != nil {
		return err
	}
	if len(names) > 0 {
		requested := make(map[string]bool, len(names))
		for _, name := range names {
			requested[name] = true
		}
		for name := range requested {
			found := false
			for _, item := range items {
				if name == item.Name {
					found = true
				}
			}
			if !found {
				return fmt.Errorf("unknown AVDA Skill %q", name)
			}
		}
		filtered := items[:0]
		for _, item := range items {
			if requested[item.Name] {
				filtered = append(filtered, item)
			}
		}
		items = filtered
	}
	var actions []action
	for _, target := range targets {
		if err := checkBasePath(target.Base); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return err
		}
		for _, skill := range items {
			destination := filepath.Join(target.Base, skill.Name)
			info, err := os.Lstat(destination)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			item := target
			item.Name, item.Skill = skill.Name, skill
			if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
				item.State, item.Info = "blocked", "destination is not a regular directory"
			} else {
				manifest, manifestErr := readManifest(destination)
				if manifestErr != nil || manifest.Installer != installerName {
					item.State, item.Info = "unmanaged", "no valid AVDA installer marker"
				} else {
					current, readErr := readRegularFile(filepath.Join(destination, "SKILL.md"))
					if readErr == nil && hashBytes(current) == manifest.Files["SKILL.md"] && !hasUntrackedFiles(destination) {
						item.State = "remove"
					} else {
						item.State, item.Info = "modified", "installed folder has local edits or untracked files"
					}
				}
			}
			if force && (item.State == "modified" || item.State == "unmanaged") {
				item.State = "remove-with-backup"
			}
			actions = append(actions, item)
		}
	}
	printPlan(actions, "uninstall")
	for _, item := range actions {
		if item.State == "modified" || item.State == "unmanaged" || item.State == "blocked" {
			return errors.New("uninstall stopped: resolve conflicts or use --force to preserve the folder as a backup")
		}
	}
	if !apply {
		fmt.Println("Preview only. Add --apply to uninstall; add --force to back up modified or unmanaged folders.")
		return nil
	}
	for _, item := range actions {
		destination := filepath.Join(item.Base, item.Name)
		if item.State == "remove-with-backup" {
			backup, err := backupDir(item.Base, destination, item.Name)
			if err != nil {
				return err
			}
			fmt.Printf("  preserved backup: %s\n", backup)
			continue
		}
		if err := os.RemoveAll(destination); err != nil {
			return fmt.Errorf("remove %s: %w", destination, err)
		}
	}
	return nil
}

func checkBasePath(base string) error {
	volume := filepath.VolumeName(base)
	remainder := strings.TrimPrefix(base, volume)
	current := volume + string(filepath.Separator)
	for _, part := range strings.Split(strings.Trim(remainder, string(filepath.Separator)), string(filepath.Separator)) {
		if part == "" {
			continue
		}
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("refusing to use a symlink in Skill destination path: %s", current)
		}
	}
	return nil
}

func readManifest(dir string) (managedManifest, error) {
	data, err := readRegularFile(filepath.Join(dir, ".avda-managed.json"))
	if err != nil {
		return managedManifest{}, err
	}
	var manifest managedManifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		return managedManifest{}, err
	}
	return manifest, nil
}

func readRegularFile(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("not a regular file")
	}
	return os.ReadFile(path)
}

func hasUntrackedFiles(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return true
	}
	for _, entry := range entries {
		if entry.Name() != "SKILL.md" && entry.Name() != ".avda-managed.json" {
			return true
		}
	}
	return false
}

func hashBytes(data []byte) string {
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:])
}

func writeAtomic(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	file, err := os.CreateTemp(dir, ".avda-skills-*tmp")
	if err != nil {
		return err
	}
	temporary := file.Name()
	defer os.Remove(temporary)
	if err := file.Chmod(mode); err != nil {
		_ = file.Close()
		return err
	}
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	if err := os.Rename(temporary, path); err == nil {
		return nil
	}
	// Windows does not replace an existing destination with Rename. Move the
	// old file aside and restore it if replacing the file fails.
	old := path + ".avda-old-" + fmt.Sprintf("%d", time.Now().UnixNano())
	if _, err := os.Lstat(path); err != nil {
		return err
	}
	if err := os.Rename(path, old); err != nil {
		return err
	}
	if err := os.Rename(temporary, path); err != nil {
		_ = os.Rename(old, path)
		return err
	}
	return os.Remove(old)
}

func backupDir(base, source, name string) (string, error) {
	backupRoot := filepath.Join(base, ".avda-backups")
	if info, err := os.Lstat(backupRoot); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return "", errors.New("refusing to use a symlink as backup directory")
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	if err := os.MkdirAll(backupRoot, 0700); err != nil {
		return "", err
	}
	stamp := time.Now().UTC().Format("20060102T150405.000000000")
	backup := filepath.Join(backupRoot, name+"-"+stamp)
	if _, err := os.Lstat(backup); err == nil {
		return "", errors.New("backup path already exists")
	}
	if err := os.Rename(source, backup); err != nil {
		return "", err
	}
	return backup, nil
}

func printPlan(actions []action, operation string) {
	if len(actions) == 0 {
		fmt.Printf("No AVDA Skills to %s.\n", operation)
		return
	}
	for _, item := range actions {
		fmt.Printf("%-12s %-7s %-30s %-20s %s", item.Agent, item.Scope, item.Name, item.State, filepath.Join(item.Base, item.Name))
		if item.Info != "" {
			fmt.Printf(" (%s)", item.Info)
		}
		fmt.Println()
	}
}

func splitNames(value string) []string {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	parts := strings.Split(value, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if name := strings.TrimSpace(part); name != "" {
			out = append(out, name)
		}
	}
	return out
}
