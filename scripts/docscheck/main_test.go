package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckReadmeParity(t *testing.T) {
	dir := t.TempDir()
	en := filepath.Join(dir, "README.md")
	id := filepath.Join(dir, "README.id.md")

	baseEN := "# AlurJet\n\n## Quickstart\n\n```bash\necho hi\n```\n"
	baseID := "# AlurJet\n\n## Panduan cepat\n\n```bash\necho halo\n```\n"

	if err := os.WriteFile(en, []byte(baseEN), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(id, []byte(baseID), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := checkReadmeParity(en, id); err != nil {
		t.Fatalf("expected matching READMEs to pass, got %v", err)
	}

	// Heading count mismatch must fail.
	if err := os.WriteFile(id, []byte(baseID+"\n### Extra\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := checkReadmeParity(en, id); err == nil || !strings.Contains(err.Error(), "heading count mismatch") {
		t.Fatalf("expected heading count mismatch error, got %v", err)
	}

	// Code fence language mismatch must fail.
	badLang := "# AlurJet\n\n## Panduan cepat\n\n```sh\necho halo\n```\n"
	if err := os.WriteFile(id, []byte(badLang), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := checkReadmeParity(en, id); err == nil || !strings.Contains(err.Error(), "code block language mismatch") {
		t.Fatalf("expected code block language mismatch error, got %v", err)
	}
}

func TestValidateFileLinks(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "exists.md")
	if err := os.WriteFile(target, []byte("# Exists\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	doc := filepath.Join(dir, "index.md")
	content := "Valid [link](exists.md#top) and [ext](https://example.com) and broken [missing](nope.md).\n"
	errs := validateFileLinks(doc, content)
	if len(errs) != 1 || !strings.Contains(errs[0], "nope.md") {
		t.Fatalf("expected exactly 1 broken link error for nope.md, got %v", errs)
	}
}
