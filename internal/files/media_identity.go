package files

import (
	"encoding/xml"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
)

type MediaIdentity struct {
	Number        string   `json:"number,omitempty"`
	Confidence    string   `json:"confidence"`
	Variants      []string `json:"variants,omitempty"`
	KnownSuffix   string   `json:"known_suffix,omitempty"`
	UnknownSuffix string   `json:"unknown_suffix,omitempty"`
}

var (
	fc2IdentityPattern      = regexp.MustCompile(`(?i)^FC2[-_ ]?PPV[-_ ]?([0-9]{5,})(.*)$`)
	standardIdentityPattern = regexp.MustCompile(`(?i)^([a-z0-9]{2,10})[-_. ]+([0-9]{2,6})(.*)$`)
	partVariantPattern      = regexp.MustCompile(`(?i)(?:[_ .-]+(?:CD|DISC|PART|PT)[ _.-]*0*([1-9][0-9]*)|\(0*([1-9][0-9]*)\))$`)
	qualityVariantPattern   = regexp.MustCompile(`(?i)(?:[ ._-]+(2160P|1080P|720P|480P|4K|8K|HD|FHD|H\.?265|H\.?264|HEVC|AVC|X264|X265|REMUX|BLURAY|WEB[-_ ]?DL|WEB))$`)
	tmaCompactPattern       = regexp.MustCompile(`(?i)^(T[0-9]{1,2})([0-9]{3})$`)
	tmaDigitPattern         = regexp.MustCompile(`(?i)^([0-9]{2}ID)([0-9]{3})$`)
	caribbeanPattern        = regexp.MustCompile(`(?i)^CARIBBEANCOM[-_ ]([0-9]{6})[-_ ]([0-9]{3})$`)
	noCodePattern           = regexp.MustCompile(`(?i)^(N[0-9]{4}|RB[0-9]{3}|LB[0-9]{4}|SR[0-9]{3}|HEYZO[-_ ]?[0-9]{3,5}|MKD[-_ ]?S[0-9]{1,4}|S2M(?:BD)?[-_ ]?[0-9]{2,4}|[0-9]{4}GIRL[-_ ]?[0-9]{4,6})$`)
)

// ParseMediaIdentity separates a recognizable work number from common file
// variants. It intentionally returns no number when the filename is ambiguous.
func ParseMediaIdentity(filename string) MediaIdentity {
	return parseMediaIdentity(filename, true)
}

func parseMediaIdentity(filename string, keepPartSuffix bool) MediaIdentity {
	stem := strings.TrimSuffix(filepath.Base(filename), filepath.Ext(filename))
	upper := strings.ToUpper(strings.TrimSpace(stem))
	upper = strings.TrimPrefix(upper, "[")
	upper = regexp.MustCompile(`^[A-Z0-9.-]+\.[A-Z]{2,}@`).ReplaceAllString(upper, "")
	variants := make([]string, 0, 3)
	knownSuffix := ""
	unknownSuffix := ""
	working := upper
	for {
		if match := partVariantPattern.FindStringSubmatch(working); len(match) > 0 {
			part := match[1]
			if part == "" {
				part = match[2]
			}
			variants = append(variants, "第 "+part+" 段")
			if keepPartSuffix {
				knownSuffix = match[0] + knownSuffix
			}
			working = strings.TrimSpace(working[:len(working)-len(match[0])])
			continue
		}
		if match := qualityVariantPattern.FindStringSubmatch(working); len(match) > 0 {
			variants = append(variants, strings.ToUpper(strings.ReplaceAll(match[1], " ", "")))
			knownSuffix = match[0] + knownSuffix
			working = strings.TrimSpace(working[:len(working)-len(match[0])])
			continue
		}
		break
	}
	if strings.HasSuffix(working, "-CH") || strings.HasSuffix(working, "_CH") || strings.HasSuffix(working, "-C") || strings.HasSuffix(working, "_C") {
		marker := "C"
		if strings.HasSuffix(working, "-CH") || strings.HasSuffix(working, "_CH") {
			marker = "CH"
		}
		variants = append(variants, "字幕版 "+marker)
		knownSuffix = working[len(working)-len(marker)-1:] + knownSuffix
		working = strings.TrimSpace(working[:len(working)-len(marker)-1])
	}
	number := ""
	if match := fc2IdentityPattern.FindStringSubmatch(working); len(match) > 1 {
		number = "FC2-PPV-" + match[1]
		suffix := strings.Trim(match[2], "-_. ")
		if suffix != "" {
			unknownSuffix = suffix
			variants = append(variants, "待核对尾缀 "+suffix)
		}
	} else if match := caribbeanPattern.FindStringSubmatch(working); len(match) > 2 {
		number = "CARIBBEANCOM-" + match[1] + "-" + match[2]
	} else if match := tmaCompactPattern.FindStringSubmatch(working); len(match) > 2 {
		number = strings.ToUpper(match[1]) + "-" + match[2]
	} else if match := tmaDigitPattern.FindStringSubmatch(working); len(match) > 2 {
		number = strings.ToUpper(match[1]) + "-" + match[2]
	} else if noCodePattern.MatchString(working) {
		number = strings.ToUpper(strings.NewReplacer("_", "-", " ", "-").Replace(working))
	} else if strings.HasPrefix(working, "CARIBBEANCOM") {
		// Avoid accepting a valid-looking prefix from a known conflicting vendor form.
	} else if match := standardIdentityPattern.FindStringSubmatch(working); len(match) > 2 {
		number = strings.ToUpper(match[1]) + "-" + match[2]
		suffix := strings.Trim(match[3], "-_. ")
		if suffix != "" {
			unknownSuffix = suffix
			variants = append(variants, "待核对尾缀 "+suffix)
		}
	}
	confidence := "none"
	if number != "" {
		confidence = "recognized"
		for _, variant := range variants {
			if strings.HasPrefix(variant, "待核对尾缀") {
				confidence = "needs_review"
				break
			}
		}
	}
	return MediaIdentity{Number: number, Confidence: confidence, Variants: variants, KnownSuffix: knownSuffix, UnknownSuffix: unknownSuffix}
}

type NFOEvidence struct {
	Number      string              `json:"number,omitempty"`
	Title       string              `json:"title,omitempty"`
	Description string              `json:"description,omitempty"`
	ReleaseDate string              `json:"release_date,omitempty"`
	Runtime     int                 `json:"runtime,omitempty"`
	Director    string              `json:"director,omitempty"`
	Maker       string              `json:"maker,omitempty"`
	Series      string              `json:"series,omitempty"`
	Actors      []string            `json:"actors,omitempty"`
	Genres      []string            `json:"genres,omitempty"`
	Images      []NFOImageReference `json:"images,omitempty"`
	Valid       bool                `json:"valid"`
	Warning     string              `json:"warning,omitempty"`
}

type NFOImageReference struct {
	Role string `json:"role"`
	Path string `json:"path"`
}

type nfoEvidenceXML struct {
	Title         string   `xml:"title"`
	OriginalTitle string   `xml:"originaltitle"`
	Num           string   `xml:"num"`
	Plot          string   `xml:"plot"`
	Premiered     string   `xml:"premiered"`
	Runtime       int      `xml:"runtime"`
	Director      string   `xml:"director"`
	Studio        string   `xml:"studio"`
	Set           string   `xml:"set"`
	Genres        []string `xml:"genre"`
	Actors        []struct {
		Name string `xml:"name"`
	} `xml:"actor"`
	Thumb *struct {
		Aspect string `xml:"aspect,attr"`
		Path   string `xml:",chardata"`
	} `xml:"thumb"`
	Fanart struct {
		Thumbs []struct {
			Path string `xml:",chardata"`
		} `xml:"thumb"`
	} `xml:"fanart"`
	IDs []struct {
		Type    string `xml:"type,attr"`
		Default string `xml:"default,attr"`
		Value   string `xml:",chardata"`
	} `xml:"uniqueid"`
}

// ParseNFOEvidence reads identity fields only. It never resolves XML entities
// or fetches paths and does not modify the source document.
func ParseNFOEvidence(raw string) NFOEvidence {
	var value nfoEvidenceXML
	if err := xml.Unmarshal([]byte(raw), &value); err != nil {
		return NFOEvidence{Valid: false, Warning: "NFO XML 无法解析；原文仍可查看。"}
	}
	number := strings.TrimSpace(value.Num)
	if number == "" {
		for _, id := range value.IDs {
			if strings.EqualFold(strings.TrimSpace(id.Type), "jav") || strings.EqualFold(strings.TrimSpace(id.Default), "true") {
				if candidate := strings.TrimSpace(id.Value); candidate != "" {
					number = candidate
					break
				}
			}
		}
	}
	title := strings.TrimSpace(value.Title)
	if title == "" {
		title = strings.TrimSpace(value.OriginalTitle)
	}
	evidence := NFOEvidence{
		Number: number, Title: title, Description: strings.TrimSpace(value.Plot),
		ReleaseDate: strings.TrimSpace(value.Premiered), Runtime: value.Runtime,
		Director: strings.TrimSpace(value.Director), Maker: strings.TrimSpace(value.Studio),
		Series: strings.TrimSpace(value.Set), Genres: compactNFOStrings(value.Genres), Valid: true,
	}
	for _, actor := range value.Actors {
		if name := strings.TrimSpace(actor.Name); name != "" {
			evidence.Actors = append(evidence.Actors, name)
		}
	}
	if value.Thumb != nil {
		role := strings.TrimSpace(value.Thumb.Aspect)
		if role == "" {
			role = "poster"
		}
		if imagePath, ok := safeNFOImagePath(value.Thumb.Path); ok {
			evidence.Images = append(evidence.Images, NFOImageReference{Role: role, Path: imagePath})
		}
	}
	for index, image := range value.Fanart.Thumbs {
		role := "backdrop"
		if index > 0 {
			role = "screenshot"
		}
		if imagePath, ok := safeNFOImagePath(image.Path); ok {
			evidence.Images = append(evidence.Images, NFOImageReference{Role: role, Path: imagePath})
		}
	}
	return evidence
}

func compactNFOStrings(values []string) []string {
	result := make([]string, 0, len(values))
	for _, value := range values {
		if value = strings.TrimSpace(value); value != "" {
			result = append(result, value)
		}
	}
	return result
}

func safeNFOImagePath(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.Contains(raw, "://") || strings.Contains(raw, "\\") || filepath.IsAbs(raw) || filepath.VolumeName(raw) != "" {
		return "", false
	}
	clean := filepath.ToSlash(filepath.Clean(filepath.FromSlash(raw)))
	if !safeRelative(clean) {
		return "", false
	}
	return clean, true
}

type STRMReference struct {
	Content string `json:"content"`
	Valid   bool   `json:"valid"`
	Target  string `json:"target,omitempty"`
	Warning string `json:"warning,omitempty"`
}

func validateSTRMTarget(raw string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.User != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return "", false
	}
	return u.String(), true
}
