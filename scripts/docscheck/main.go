package main

import (
	"bufio"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

type docStructure struct {
	Headings   []int
	CodeFences []string
}

var (
	headingRe  = regexp.MustCompile(`^(#{1,6})\s+`)
	linkRe     = regexp.MustCompile(`\[[^\]]*\]\(([^)]+)\)`)
	inlineCode = regexp.MustCompile("`[^`]*`")
)

func main() {
	root := "."
	if len(os.Args) > 1 && strings.TrimSpace(os.Args[1]) != "" {
		root = os.Args[1]
	}

	if err := runChecks(root); err != nil {
		fmt.Fprintf(os.Stderr, "docs-check failed:\n%v\n", err)
		os.Exit(1)
	}
	fmt.Println("docs-check passed: bilingual README parity and all local markdown links verified.")
}

func runChecks(root string) error {
	var errs []string

	enPath := filepath.Join(root, "README.md")
	idPath := filepath.Join(root, "README.id.md")
	if err := checkReadmeParity(enPath, idPath); err != nil {
		errs = append(errs, err.Error())
	}

	linkErrs := checkMarkdownLinks(root)
	errs = append(errs, linkErrs...)

	if len(errs) > 0 {
		return fmt.Errorf("%s", strings.Join(errs, "\n"))
	}
	return nil
}

func parseStructure(content string) docStructure {
	var st docStructure
	inFence := false
	fenceChar := byte(0)

	scanner := bufio.NewScanner(strings.NewReader(content))
	for scanner.Scan() {
		line := strings.TrimRight(scanner.Text(), "\r")
		trimmed := strings.TrimSpace(line)

		if !inFence && (strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~")) {
			inFence = true
			fenceChar = trimmed[0]
			lang := strings.TrimSpace(strings.TrimLeft(trimmed, string(fenceChar)))
			st.CodeFences = append(st.CodeFences, lang)
			continue
		}
		if inFence && strings.HasPrefix(trimmed, strings.Repeat(string(fenceChar), 3)) {
			inFence = false
			fenceChar = 0
			continue
		}
		if inFence {
			continue
		}

		if m := headingRe.FindStringSubmatch(line); m != nil {
			st.Headings = append(st.Headings, len(m[1]))
		}
	}
	return st
}

func checkReadmeParity(pathA, pathB string) error {
	rawA, err := os.ReadFile(pathA) // #nosec G304 -- local documentation path from repository root
	if err != nil {
		return fmt.Errorf("read %s: %w", pathA, err)
	}
	rawB, err := os.ReadFile(pathB) // #nosec G304 -- local documentation path from repository root
	if err != nil {
		return fmt.Errorf("read %s: %w", pathB, err)
	}

	stA := parseStructure(string(rawA))
	stB := parseStructure(string(rawB))

	if len(stA.Headings) != len(stB.Headings) {
		return fmt.Errorf("README heading count mismatch: %s has %d, %s has %d", pathA, len(stA.Headings), pathB, len(stB.Headings))
	}
	for i := range stA.Headings {
		if stA.Headings[i] != stB.Headings[i] {
			return fmt.Errorf("README heading level mismatch at index %d: %s has H%d, %s has H%d", i+1, pathA, stA.Headings[i], pathB, stB.Headings[i])
		}
	}

	if len(stA.CodeFences) != len(stB.CodeFences) {
		return fmt.Errorf("README code block count mismatch: %s has %d, %s has %d", pathA, len(stA.CodeFences), pathB, len(stB.CodeFences))
	}
	for i := range stA.CodeFences {
		if stA.CodeFences[i] != stB.CodeFences[i] {
			return fmt.Errorf("README code block language mismatch at index %d: %s has %q, %s has %q", i+1, pathA, stA.CodeFences[i], pathB, stB.CodeFences[i])
		}
	}
	return nil
}

func checkMarkdownLinks(root string) []string {
	var errs []string
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			errs = append(errs, fmt.Sprintf("walk %s: %v", path, err))
			return nil
		}
		if d.IsDir() {
			name := d.Name()
			if name == ".git" || name == "bin" || name == "dist" || name == "vendor" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(strings.ToLower(d.Name()), ".md") {
			return nil
		}
		raw, rErr := os.ReadFile(path) // #nosec G304 -- discovered markdown file inside repository
		if rErr != nil {
			errs = append(errs, fmt.Sprintf("read %s: %v", path, rErr))
			return nil
		}
		errs = append(errs, validateFileLinks(path, string(raw))...)
		return nil
	})
	return errs
}

func validateFileLinks(filePath, content string) []string {
	var errs []string
	dir := filepath.Dir(filePath)
	inFence := false
	lineNo := 0

	scanner := bufio.NewScanner(strings.NewReader(content))
	for scanner.Scan() {
		lineNo++
		line := strings.TrimRight(scanner.Text(), "\r")
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			inFence = !inFence
			continue
		}
		if inFence {
			continue
		}

		cleaned := inlineCode.ReplaceAllString(line, "")
		for _, match := range linkRe.FindAllStringSubmatch(cleaned, -1) {
			target := strings.TrimSpace(match[1])
			if target == "" ||
				strings.HasPrefix(target, "#") ||
				strings.HasPrefix(target, "http://") ||
				strings.HasPrefix(target, "https://") ||
				strings.HasPrefix(target, "mailto:") {
				continue
			}
			// Strip optional title or anchor fragment.
			if idx := strings.IndexAny(target, " \t"); idx >= 0 {
				target = target[:idx]
			}
			if idx := strings.Index(target, "#"); idx >= 0 {
				target = target[:idx]
			}
			if target == "" {
				continue
			}
			resolved := filepath.Join(dir, filepath.FromSlash(target))
			if _, err := os.Stat(resolved); err != nil {
				errs = append(errs, fmt.Sprintf("%s:%d: broken link %q", filepath.ToSlash(filePath), lineNo, match[1]))
			}
		}
	}
	return errs
}
