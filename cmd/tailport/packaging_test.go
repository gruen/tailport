package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

// packagingField returns the first capture group of re over the file at
// path (relative to the repo root), failing the test if it doesn't match.
func packagingField(t *testing.T, path string, re *regexp.Regexp) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", path))
	if err != nil {
		t.Fatal(err)
	}
	m := re.FindSubmatch(b)
	if m == nil {
		t.Fatalf("%s: no match for %v", path, re)
	}
	return string(m[1])
}

// TestPackagingDescriptionsAgree pins the one-line description (kata jhvm):
// the brew formula's desc, both PKGBUILDs' pkgdesc (tailport-bin appends
// " (prebuilt binary)") and both .SRCINFOs must be the same sentence, so a
// future edit can't update one packaging surface and strand the others.
// Homebrew's audit also requires desc to be at most 80 characters and not to
// end with a period.
func TestPackagingDescriptionsAgree(t *testing.T) {
	const binSuffix = " (prebuilt binary)"
	brew := packagingField(t, "packaging/brew/tailport.rb", regexp.MustCompile(`(?m)^\s*desc "([^"]*)"`))
	pkg := regexp.MustCompile(`(?m)^pkgdesc="([^"]*)"`)
	srcinfo := regexp.MustCompile(`(?m)^\s*pkgdesc = (.*)$`)

	got := map[string]string{
		"aur/tailport/PKGBUILD":     packagingField(t, "packaging/aur/tailport/PKGBUILD", pkg),
		"aur/tailport/.SRCINFO":     packagingField(t, "packaging/aur/tailport/.SRCINFO", srcinfo),
		"aur/tailport-bin/PKGBUILD": packagingField(t, "packaging/aur/tailport-bin/PKGBUILD", pkg),
		"aur/tailport-bin/.SRCINFO": packagingField(t, "packaging/aur/tailport-bin/.SRCINFO", srcinfo),
	}
	for name, d := range got {
		if strings.Contains(name, "-bin") {
			if !strings.HasSuffix(d, binSuffix) {
				t.Errorf("%s pkgdesc %q lacks the %q suffix", name, d, binSuffix)
			}
			d = strings.TrimSuffix(d, binSuffix)
		}
		if d != brew {
			t.Errorf("%s description %q != brew desc %q", name, d, brew)
		}
	}

	if n := utf8.RuneCountInString(brew); n > 80 {
		t.Errorf("brew desc is %d chars, Homebrew's audit allows at most 80: %q", n, brew)
	}
	if strings.HasSuffix(brew, ".") {
		t.Errorf("brew desc must not end with a period (brew audit): %q", brew)
	}
}

// TestReadmePlatformsMatchBuildMatrix pins the README's "Supported platforms"
// list (bullets of the form "- `goos/goarch` — ...", inside the Install
// section) to build.yml's build matrix, so a release target can't be added or
// dropped without the README saying so (kata srwm; "Docs stay honest").
func TestReadmePlatformsMatchBuildMatrix(t *testing.T) {
	wf, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", "build.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Jobs struct {
			Build struct {
				Strategy struct {
					Matrix struct {
						Include []struct {
							GOOS   string `yaml:"goos"`
							GOARCH string `yaml:"goarch"`
						} `yaml:"include"`
					} `yaml:"matrix"`
				} `yaml:"strategy"`
			} `yaml:"build"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(wf, &doc); err != nil {
		t.Fatalf("parse build.yml: %v", err)
	}
	matrix := map[string]bool{}
	for _, e := range doc.Jobs.Build.Strategy.Matrix.Include {
		matrix[e.GOOS+"/"+e.GOARCH] = true
	}
	if len(matrix) == 0 {
		t.Fatal("parsed no targets from build.yml jobs.build.strategy.matrix.include")
	}

	readme, err := os.ReadFile(filepath.Join("..", "..", "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(readme)
	start := strings.Index(s, "\n## Install\n")
	if start < 0 {
		t.Fatal("README has no '## Install' section")
	}
	sec := s[start+1:]
	if end := strings.Index(sec[len("## Install"):], "\n## "); end >= 0 {
		sec = sec[:len("## Install")+end]
	}
	bullet := regexp.MustCompile("(?m)^- `([a-z0-9]+/[a-z0-9]+)`")
	documented := map[string]bool{}
	for _, m := range bullet.FindAllStringSubmatch(sec, -1) {
		documented[m[1]] = true
	}
	if len(documented) == 0 {
		t.Fatal("parsed no platforms from the README Install section's '- `goos/goarch`' bullets -- the list moved or its format changed; update this test")
	}

	for target := range matrix {
		if !documented[target] {
			t.Errorf("build.yml builds %s but the README Install platform list doesn't mention it -- doc drift", target)
		}
	}
	for target := range documented {
		if !matrix[target] {
			t.Errorf("README lists %s as a supported platform but build.yml's matrix doesn't build it -- doc drift", target)
		}
	}
}
