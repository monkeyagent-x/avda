package httpapi

import (
	"path/filepath"
	"strings"

	"avda/internal/domain"
)

type importDirectoryChoice struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

func importDirectoryChoices(roots []string) []importDirectoryChoice {
	choices := make([]importDirectoryChoice, 0, len(roots))
	counts := make(map[string]int)
	for _, root := range roots {
		label := filepath.Base(filepath.Clean(root))
		if label == "." || label == string(filepath.Separator) || strings.TrimSpace(label) == "" {
			label = "导入目录"
		}
		counts[label]++
		choices = append(choices, importDirectoryChoice{ID: domain.ImportRootKey(root), Label: label})
	}
	for index := range choices {
		if counts[choices[index].Label] > 1 {
			choices[index].Label += " · " + choices[index].ID[len("import:"):]
		}
	}
	return choices
}
