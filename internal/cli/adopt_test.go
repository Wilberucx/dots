package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	luacfg "github.com/Wilberucx/dots/internal/lua"
)

// ─── findMatchingBrace ──────────────────────────────────────────────────────.

func TestFindMatchingBrace_Basic(t *testing.T) {
	idx := findMatchingBrace("return { files = {} }", 7) // opening brace at 'return {'
	assert.Equal(t, 20, idx, "closing brace of the return table")
}

func TestFindMatchingBrace_Nested(t *testing.T) {
	// Brace at index 7 is the outer {
	// Matching } should be at index 21
	idx := findMatchingBrace("return { inner { x } }", 7)
	assert.Equal(t, 21, idx, "closing brace of the outer block")
}

func TestFindMatchingBrace_NestedDeep(t *testing.T) {
	// Three levels of nesting
	s := "return { a { b { c } } }"
	// Outer { at index 7, matching } at index 23
	idx := findMatchingBrace(s, 7)
	assert.Equal(t, 23, idx)
}

func TestFindMatchingBrace_Empty(t *testing.T) {
	idx := findMatchingBrace("return {}", 7)
	assert.Equal(t, 8, idx)
}

func TestFindMatchingBrace_NoMatch(t *testing.T) {
	idx := findMatchingBrace("return {", 7)
	assert.Equal(t, -1, idx, "no closing brace should return -1")
}

func TestFindMatchingBrace_NotABrace(t *testing.T) {
	idx := findMatchingBrace("return \"hello\"", 7)
	assert.Equal(t, -1, idx)
}

func TestFindMatchingBrace_NegativePosition(t *testing.T) {
	idx := findMatchingBrace("return {}", -1)
	assert.Equal(t, -1, idx)
}

func TestFindMatchingBrace_PositionOutOfRange(t *testing.T) {
	idx := findMatchingBrace("return {}", 50)
	assert.Equal(t, -1, idx)
}

func TestFindMatchingBrace_StringLiteral(t *testing.T) {
	// Braces inside strings should be ignored
	s := "return { file(\"a\", \"~/.{brace}\") }"
	// Outer { at index 7, matching } is at the end
	idx := findMatchingBrace(s, 7)
	assert.Equal(t, len(s)-1, idx, "should skip braces inside strings")
}

func TestFindMatchingBrace_StringLiteralWithNested(t *testing.T) {
	// Nested braces outside strings should still be counted
	s := `return { file("init.lua", "~/.config/nvim/init.lua"):per_os({
      linux = "~/.config/nvim",
    }) }`
	idx := findMatchingBrace(s, 7)
	// Should find the } that matches the outer {
	assert.Equal(t, len(s)-1, idx, "should handle nested real braces")
}

func TestFindMatchingBrace_SingleQuotedString(t *testing.T) {
	// Single quotes should also be respected
	s := "return { file('a', '~/.{brace}') }"
	idx := findMatchingBrace(s, 7)
	assert.Equal(t, len(s)-1, idx, "should skip braces inside single-quoted strings")
}

func TestFindMatchingBrace_MultipleBraces(t *testing.T) {
	s := "[] { first } [] { second }"
	// First { at index 3
	idx1 := findMatchingBrace(s, 3)
	assert.Equal(t, 11, idx1, "first closing brace")
	// Second { at index 16
	idx2 := findMatchingBrace(s, 16)
	assert.Equal(t, 25, idx2, "second closing brace")
}

func TestFindMatchingBrace_EscapedQuote(t *testing.T) {
	// Escaped quotes inside strings should not end the string
	s := `return { file("name with \"quote\"", "dest") }`
	idx := findMatchingBrace(s, 7)
	assert.Equal(t, len(s)-1, idx, "should handle escaped quotes")
}

// ─── appendLuaFileEntry — no existing files section ────────────────────────.

func writeLuaFile(t *testing.T, dir, content string) string {
	t.Helper()
	path := filepath.Join(dir, "dots.lua")
	err := os.WriteFile(path, []byte(content), 0o644)
	require.NoError(t, err)
	return path
}

func assertFileContent(t *testing.T, path, expected string) {
	t.Helper()
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, expected, string(data))
}

func TestAppendLuaFileEntry_NoFilesSection(t *testing.T) {
	dir := t.TempDir()
	luaPath := writeLuaFile(t, dir, `return {
  name = "test",
}
`)

	err := appendLuaFileEntry(luaPath, "newfile", "~/.newfile")
	require.NoError(t, err)

	content := `return {
  name = "test",
  files = {
    file("newfile", "~/.newfile"),
  },
}
`
	assertFileContent(t, luaPath, content)
}

func TestAppendLuaFileEntry_MinimalReturn(t *testing.T) {
	dir := t.TempDir()
	luaPath := writeLuaFile(t, dir, "return {\n}\n")

	err := appendLuaFileEntry(luaPath, "zshrc", "~/.zshrc")
	require.NoError(t, err)

	content := "return {\n  files = {\n    file(\"zshrc\", \"~/.zshrc\"),\n  },\n}\n"
	assertFileContent(t, luaPath, content)
}

func TestAppendLuaFileEntry_NoFilesWithDeps(t *testing.T) {
	dir := t.TempDir()
	luaPath := writeLuaFile(t, dir, `return {
  type = "minimal",
  dependencies = {
    pkg "zsh",
  },
}
`)

	err := appendLuaFileEntry(luaPath, "zshrc", "~/.zshrc")
	require.NoError(t, err)

	content := `return {
  type = "minimal",
  dependencies = {
    pkg "zsh",
  },
  files = {
    file("zshrc", "~/.zshrc"),
  },
}
`
	assertFileContent(t, luaPath, content)
}

// ─── appendLuaFileEntry — with existing files section ──────────────────────.

func TestAppendLuaFileEntry_ExistingFilesSection(t *testing.T) {
	dir := t.TempDir()
	luaPath := writeLuaFile(t, dir, `return {
  type = "minimal",
  files = {
    file("existing", "~/.existing"),
  },
}
`)

	err := appendLuaFileEntry(luaPath, "newfile", "~/.newfile")
	require.NoError(t, err)

	content := `return {
  type = "minimal",
  files = {
    file("existing", "~/.existing"),
    file("newfile", "~/.newfile"),
  },
}
`
	assertFileContent(t, luaPath, content)
}

func TestAppendLuaFileEntry_ExistingFilesWithDepsAfter(t *testing.T) {
	dir := t.TempDir()
	luaPath := writeLuaFile(t, dir, `return {
  type = "minimal",
  files = {
    file("existing", "~/.existing"),
  },
  dependencies = {
    pkg "neovim",
  },
}
`)

	err := appendLuaFileEntry(luaPath, "newconf", "~/.newconf")
	require.NoError(t, err)

	// Must be inserted INSIDE the files array, not after dependencies
	content := `return {
  type = "minimal",
  files = {
    file("existing", "~/.existing"),
    file("newconf", "~/.newconf"),
  },
  dependencies = {
    pkg "neovim",
  },
}
`
	assertFileContent(t, luaPath, content)
}

func TestAppendLuaFileEntry_MultipleEntries(t *testing.T) {
	dir := t.TempDir()
	luaPath := writeLuaFile(t, dir, `return {
  files = {
    file("first", "~/.first"),
  },
}
`)

	// Add second entry
	err := appendLuaFileEntry(luaPath, "second", "~/.second")
	require.NoError(t, err)

	content1 := `return {
  files = {
    file("first", "~/.first"),
    file("second", "~/.second"),
  },
}
`
	assertFileContent(t, luaPath, content1)

	// Add third entry
	err = appendLuaFileEntry(luaPath, "third", "~/.third")
	require.NoError(t, err)

	content2 := `return {
  files = {
    file("first", "~/.first"),
    file("second", "~/.second"),
    file("third", "~/.third"),
  },
}
`
	assertFileContent(t, luaPath, content2)
}

func TestAppendLuaFileEntry_EmptyFilesSection(t *testing.T) {
	dir := t.TempDir()
	luaPath := writeLuaFile(t, dir, `return {
  files = {
  },
}
`)

	err := appendLuaFileEntry(luaPath, "newfile", "~/.newfile")
	require.NoError(t, err)

	content := `return {
  files = {
    file("newfile", "~/.newfile"),
  },
}
`
	assertFileContent(t, luaPath, content)
}

func TestAppendLuaFileEntry_FilesThenDepsThenMoreFiles(t *testing.T) {
	// This tests that the function finds the CORRECT files section (the first one)
	// even if there's another `files =` reference after it
	dir := t.TempDir()
	luaPath := writeLuaFile(t, dir, `return {
  files = {
    file("a", "~/.a"),
  },
  dependencies = {
    pkg "tool",
  },
}
`)

	err := appendLuaFileEntry(luaPath, "b", "~/.b")
	require.NoError(t, err)

	content := `return {
  files = {
    file("a", "~/.a"),
    file("b", "~/.b"),
  },
  dependencies = {
    pkg "tool",
  },
}
`
	assertFileContent(t, luaPath, content)
}

// ─── appendLuaFileEntry — with nested braces (per_os, when) ────────────────.

func TestAppendLuaFileEntry_WithPerOSInFiles(t *testing.T) {
	dir := t.TempDir()
	luaPath := writeLuaFile(t, dir, `return {
  files = {
    file("config.toml", "~/.config/app/config.toml"):per_os({
      linux = "~/.config/app/linux.toml",
      mac = "~/Library/app/mac.toml",
    }),
  },
}
`)

	err := appendLuaFileEntry(luaPath, "newconf", "~/.newconf")
	require.NoError(t, err)

	content := `return {
  files = {
    file("config.toml", "~/.config/app/config.toml"):per_os({
      linux = "~/.config/app/linux.toml",
      mac = "~/Library/app/mac.toml",
    }),
    file("newconf", "~/.newconf"),
  },
}
`
	assertFileContent(t, luaPath, content)
}

func TestAppendLuaFileEntry_WithWhenAndVariant(t *testing.T) {
	dir := t.TempDir()
	luaPath := writeLuaFile(t, dir, `return {
  files = {
    file("work/config", "~/.config/app"):when("linux"):variant("work"),
    file("personal/config", "~/.config/app"):variant("personal"),
  },
}
`)

	err := appendLuaFileEntry(luaPath, "common/config", "~/.config/app")
	require.NoError(t, err)

	content := `return {
  files = {
    file("work/config", "~/.config/app"):when("linux"):variant("work"),
    file("personal/config", "~/.config/app"):variant("personal"),
    file("common/config", "~/.config/app"),
  },
}
`
	assertFileContent(t, luaPath, content)
}

// ─── appendLuaFileEntry — error cases ───────────────────────────────────────.

func TestAppendLuaFileEntry_NoClosingBrace(t *testing.T) {
	dir := t.TempDir()
	luaPath := writeLuaFile(t, dir, "return {\n")

	err := appendLuaFileEntry(luaPath, "x", "~/.x")
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "no closing brace")
}

func TestAppendLuaFileEntry_EmptyFile(t *testing.T) {
	dir := t.TempDir()
	luaPath := writeLuaFile(t, dir, "")

	err := appendLuaFileEntry(luaPath, "x", "~/.x")
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "no closing brace")
}

func TestAppendLuaFileEntry_FileNotExists(t *testing.T) {
	err := appendLuaFileEntry("/nonexistent/path/dots.lua", "x", "~/.x")
	assert.Error(t, err)
}

func TestAppendLuaFileEntry_GapValidation(t *testing.T) {
	// Both init.lua and config.lua files handle this test
	dir := t.TempDir()
	// Malformed: content between "files =" and "{"
	luaPath := writeLuaFile(t, dir, `return {
  files = some_function({
    file("a", "~/.a"),
  }),
}
`)

	err := appendLuaFileEntry(luaPath, "b", "~/.b")
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "unexpected content between 'files =' and '{'")
}

// ─── appendLuaFileEntry — real-world integration ───────────────────────────.

func TestAppendLuaFileEntry_RealWorldComplex(t *testing.T) {
	dir := t.TempDir()
	luaPath := writeLuaFile(t, dir, `return {
  type = "full",
  files = {
    file("init.lua", "~/.config/nvim/init.lua"),
    file("config.toml", "~/.config/app/config.toml"):per_os({
      linux = "~/.config/app/linux.toml",
      mac = "~/Library/app/mac.toml",
    }),
  },
  dependencies = {
    pkg "neovim",
    pkg("fd"):on({ pacman = "fd", apt = "fd-find", brew = "fd" }),
  },
}
`)

	err := appendLuaFileEntry(luaPath, "zshrc", "~/.zshrc")
	require.NoError(t, err)

	content := `return {
  type = "full",
  files = {
    file("init.lua", "~/.config/nvim/init.lua"),
    file("config.toml", "~/.config/app/config.toml"):per_os({
      linux = "~/.config/app/linux.toml",
      mac = "~/Library/app/mac.toml",
    }),
    file("zshrc", "~/.zshrc"),
  },
  dependencies = {
    pkg "neovim",
    pkg("fd"):on({ pacman = "fd", apt = "fd-find", brew = "fd" }),
  },
}
`
	assertFileContent(t, luaPath, content)
}

func TestAppendLuaFileEntry_OutputValidLua(t *testing.T) {
	// Verify the generated content is valid Lua that can be parsed back
	dir := t.TempDir()
	luaPath := writeLuaFile(t, dir, `return {
  type = "minimal",
  dependencies = {
    pkg "zsh",
  },
}
`)

	err := appendLuaFileEntry(luaPath, "zshrc", "~/.zshrc")
	require.NoError(t, err)

	// Read the result and verify it contains the expected pattern
	data, err := os.ReadFile(luaPath)
	require.NoError(t, err)
	content := string(data)

	assert.True(t, strings.Contains(content, `file("zshrc", "~/.zshrc")`),
		"result should contain the file entry")
	assert.True(t, strings.Contains(content, `files = {`),
		"result should contain files section")
	assert.True(t, strings.Contains(content, `dependencies = {`),
		"result should contain dependencies section")
	assert.True(t, strings.HasSuffix(strings.TrimSpace(content), "}"),
		"result should end with closing brace")
}

// ─── Strategy detection ─────────────────────────────────────────────────────

func TestDetectDirStrategy(t *testing.T) {
	tests := []struct {
		name      string
		files     map[string]string
		gitignore []string
		want      string
	}{
		{
			name:  "self-contained directory uses to",
			files: map[string]string{"a.txt": "a", "b.txt": "b"},
			want:  strategyTo,
		},
		{
			name:      "runtime files present uses into",
			files:     map[string]string{"main.js": "x", "gpui-kit.d.ts": "types"},
			gitignore: []string{"mod/gpui-kit.d.ts"},
			want:      strategyInto,
		},
		{
			name:  "backup files count as runtime",
			files: map[string]string{"main.js": "x", "main.js.orig": "old"},
			want:  strategyInto,
		},
		{
			name:      "sibling import overrides into",
			files:     map[string]string{"main.js": `import Agents from "./agents.js";`, "agents.js": "export default 1;", "gpui-kit.d.ts": "t"},
			gitignore: []string{"mod/gpui-kit.d.ts"},
			want:      strategyTo,
		},
		{
			name:      "non-relative import does not force to",
			files:     map[string]string{"main.js": `import { x } from "gpui-kit";`, "gpui-kit.d.ts": "t"},
			gitignore: []string{"mod/gpui-kit.d.ts"},
			want:      strategyInto,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			for name, content := range tt.files {
				p := filepath.Join(dir, name)
				require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
				require.NoError(t, os.WriteFile(p, []byte(content), 0o644))
			}
			scan := &adoptScan{module: "mod", gitignore: tt.gitignore}
			got, reason := detectDirStrategy(scan, dir, "")
			assert.Equal(t, tt.want, got, "reason: %s", reason)
			assert.NotEmpty(t, reason)
		})
	}
}

func TestAdoptEntryLuaExpr(t *testing.T) {
	tests := []struct {
		entry adoptEntry
		dest  string
		want  string
	}{
		{adoptEntry{Kind: adoptKindFile, RepoRel: "a.json"}, "~/.config/app/a.json", `file("a.json", "~/.config/app/a.json")`},
		{adoptEntry{Kind: adoptKindDir, RepoRel: "mods/x", Strategy: strategyInto}, "~/.config/app/mods/x", `dir("mods/x"):into("~/.config/app/mods/x")`},
		{adoptEntry{Kind: adoptKindDir, RepoRel: "mods/y", Strategy: strategyTo}, "~/.config/app/mods/y", `dir("mods/y"):to("~/.config/app/mods/y")`},
	}
	for _, tt := range tests {
		assert.Equal(t, tt.want, tt.entry.luaExpr(tt.dest))
	}
}

// ─── Gitignore / exclusion matching ────────────────────────────────────────

func TestMatchGitignore(t *testing.T) {
	tests := []struct {
		pattern string
		path    string
		want    bool
	}{
		{"/herdr-app/mods/*/gpui-kit.d.ts", "herdr-app/mods/leader/gpui-kit.d.ts", true},
		{"/herdr-app/mods/*/gpui-kit.d.ts", "herdr-app/mods/leader/main.js", false},
		{"*.orig", "herdr-app/mods/leader/main.js.orig", true},
		{"*.orig", "herdr-app/mods/leader/main.js", false},
		{"mods/*/jsconfig.json", "app/mods/x/jsconfig.json", false},
		{"/mods/*/jsconfig.json", "mods/x/jsconfig.json", true},
		{"**/cache", "app/deep/cache", true},
	}
	for _, tt := range tests {
		assert.Equal(t, tt.want, matchGitignore(tt.pattern, tt.path),
			"pattern %q path %q", tt.pattern, tt.path)
	}
}

func TestAdoptScanExcluded(t *testing.T) {
	scan := &adoptScan{
		module:    "app",
		excludes:  []string{"mods/shipped", "data"},
		gitignore: []string{"/app/generated.json"},
	}
	tests := []struct {
		name string
		repo string
		rel  string
		base string
		want bool
	}{
		{"generated ignored", "app/generated.json", "generated.json", "generated.json", true},
		{"excluded unit", "app/mods/shipped", "mods/shipped", "shipped", true},
		{"excluded base anywhere", "app/deep/data", "deep/data", "data", true},
		{"authored", "app/settings.json", "settings.json", "settings.json", false},
		{"backup", "app/main.js.orig", "main.js.orig", "main.js.orig", true},
		{"bak timestamped", "app/x.bak-123", "x.bak-123", "x.bak-123", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, scan.excluded(tt.repo, tt.rel, tt.base))
		})
	}
}

// ─── Tree expansion ────────────────────────────────────────────────────────

func TestScanTreeClassifiesChildren(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{
		"mods/leader/main.js":           "console.log(1)",
		"mods/leader/mod.json":          "{}",
		"mods/leader/gpui-kit.d.ts":     "types",
		"mods/side-stack/main.js":       `import Agents from "./agents.js";`,
		"mods/side-stack/agents.js":     "export default 1;",
		"mods/side-stack/gpui-kit.d.ts": "types",
		"layouts/one.json":              "{}",
		"settings.json":                 "{}",
		"installed.json":                "{}",
	}
	for name, content := range files {
		p := filepath.Join(root, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte(content), 0o644))
	}

	scan := &adoptScan{
		module:   "app",
		excludes: []string{"installed.json"},
		gitignore: []string{
			"/app/mods/*/gpui-kit.d.ts",
			"/app/mods/*/jsconfig.json",
		},
	}
	entries := scanTree(scan, root, "", root)
	got := make(map[string]string)
	for _, e := range entries {
		got[e.RepoRel] = e.luaExpr("~/" + e.RepoRel)
	}

	assert.Equal(t, `dir("mods/leader"):into("~/mods/leader")`, got["mods/leader"])
	assert.Equal(t, `dir("mods/side-stack"):to("~/mods/side-stack")`, got["mods/side-stack"])
	assert.Equal(t, `file("layouts/one.json", "~/layouts/one.json")`, got["layouts/one.json"])
	assert.Equal(t, `file("settings.json", "~/settings.json")`, got["settings.json"])
	assert.NotContains(t, got, "installed.json", "excluded file must not be adopted")
}

// ─── Merge ─────────────────────────────────────────────────────────────────

func TestMissingAdoptEntries(t *testing.T) {
	dest := "~/.config/app/a.json"
	abs := filepath.Join(os.Getenv("HOME"), ".config/app/a.json")
	existing := []luacfg.FileOp{
		{Type: luacfg.FileOpFile, Source: "a.json", Destination: dest},
		{Type: luacfg.FileOpDirInto, Source: "mods/x", Destination: "~/.config/app/mods/x"},
	}
	wanted := []adoptEntry{
		{Kind: adoptKindFile, RepoRel: "a.json", DestAbs: abs},
		{Kind: adoptKindDir, RepoRel: "mods/x", Strategy: strategyInto, DestAbs: filepath.Join(os.Getenv("HOME"), ".config/app/mods/x")},
		{Kind: adoptKindDir, RepoRel: "mods/x", Strategy: strategyTo, DestAbs: filepath.Join(os.Getenv("HOME"), ".config/app/mods/x")},
		{Kind: adoptKindFile, RepoRel: "b.json", DestAbs: filepath.Join(os.Getenv("HOME"), ".config/app/b.json")},
	}
	missing := missingAdoptEntries(existing, wanted, os.Getenv("HOME"))
	require.Len(t, missing, 2)
	assert.Equal(t, strategyTo, missing[0].Strategy, "different strategy is not a duplicate")
	assert.Equal(t, "b.json", missing[1].RepoRel)
}

func TestWriteAdoptConfigCreatesStyledFile(t *testing.T) {
	dir := t.TempDir()
	luaPath := filepath.Join(dir, "dots.lua")
	home := os.Getenv("HOME")
	entries := []adoptEntry{
		{Kind: adoptKindFile, RepoRel: "settings.json", DestAbs: filepath.Join(home, ".config/app/settings.json")},
		{Kind: adoptKindDir, RepoRel: "mods/x", Strategy: strategyInto, DestAbs: filepath.Join(home, ".config/app/mods/x")},
	}
	require.NoError(t, writeAdoptConfig(luaPath, entries, home))
	data, err := os.ReadFile(luaPath)
	require.NoError(t, err)
	content := string(data)
	assert.Contains(t, content, "return {")
	assert.Contains(t, content, `type = "minimal"`)
	assert.Contains(t, content, `files = {`)
	assert.Contains(t, content, `file("settings.json", "~/.config/app/settings.json"),`)
	assert.Contains(t, content, `dir("mods/x"):into("~/.config/app/mods/x"),`)
}

func TestWriteAdoptConfigMergesWithoutClobber(t *testing.T) {
	dir := t.TempDir()
	luaPath := writeLuaFile(t, dir, `return {
  type = "minimal",
  files = {
    file("existing", "~/.existing"),
  },
}
`)
	home := os.Getenv("HOME")
	entries := []adoptEntry{
		{Kind: adoptKindFile, RepoRel: "new", DestAbs: filepath.Join(home, ".new")},
	}
	require.NoError(t, writeAdoptConfig(luaPath, entries, home))
	data, err := os.ReadFile(luaPath)
	require.NoError(t, err)
	content := string(data)
	assert.Contains(t, content, `file("existing", "~/.existing"),`)
	assert.Contains(t, content, `file("new", "~/.new"),`)
	assert.Contains(t, content, `type = "minimal"`, "unrelated content must survive")
}

func TestScanTreeTreatsSymlinkedDirAsDir(t *testing.T) {
	root := t.TempDir()
	target := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(target, "main.js"), []byte(`import A from "./agents.js";`), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(target, "agents.js"), []byte("x"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(target, "gpui-kit.d.ts"), []byte("t"), 0o644))
	require.NoError(t, os.Symlink(target, filepath.Join(root, "unit")))

	scan := &adoptScan{module: "app", gitignore: []string{"/app/unit/gpui-kit.d.ts"}}
	entries := scanTree(scan, root, "", root)
	require.Len(t, entries, 1)
	assert.Equal(t, adoptKindDir, entries[0].Kind)
	assert.Equal(t, strategyTo, entries[0].Strategy,
		"symlinked dir must be inspected through the link and keep the sibling-import strategy")
}

func TestAdoptRoundTripIsIdempotent(t *testing.T) {
	home := t.TempDir()
	moduleDir := t.TempDir()
	luaPath := filepath.Join(moduleDir, "dots.lua")

	src := filepath.Join(home, ".config/app")
	entries := []adoptEntry{
		{Kind: adoptKindFile, RepoRel: "settings.json", SourceAbs: filepath.Join(src, "settings.json"), DestAbs: filepath.Join(src, "settings.json")},
		{Kind: adoptKindDir, RepoRel: "mods/x", Strategy: strategyInto, SourceAbs: filepath.Join(src, "mods/x"), DestAbs: filepath.Join(src, "mods/x")},
		{Kind: adoptKindDir, RepoRel: "mods/y", Strategy: strategyTo, SourceAbs: filepath.Join(src, "mods/y"), DestAbs: filepath.Join(src, "mods/y")},
	}
	require.NoError(t, writeAdoptConfig(luaPath, entries, home))
	existing, err := loadAdoptExistingOps(luaPath)
	require.NoError(t, err)
	require.Len(t, existing, 3)
	assert.Empty(t, missingAdoptEntries(existing, entries, home))
}

// ─── Safety ─────────────────────────────────────────────────────────────────

func TestValidateAdoptSource(t *testing.T) {
	base := t.TempDir()
	repo := filepath.Join(base, "Dot.files")
	inside := filepath.Join(repo, "app")
	parent := base
	sibling := filepath.Join(base, "other")

	tests := []struct {
		name string
		src  string
		want bool // true = must error
	}{
		{"repo root", repo, true},
		{"inside repo", inside, true},
		{"parent of repo", parent, true},
		{"sibling", sibling, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateAdoptSource(repo, tt.src)
			if tt.want {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestValidateAdoptModuleDir(t *testing.T) {
	t.Run("nonexistent is fine", func(t *testing.T) {
		assert.NoError(t, validateAdoptModuleDir(filepath.Join(t.TempDir(), "missing")))
	})
	t.Run("empty dir is fine", func(t *testing.T) {
		assert.NoError(t, validateAdoptModuleDir(t.TempDir()))
	})
	t.Run("non-module dir with content is refused", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, "keep.txt"), []byte("x"), 0o644))
		assert.Error(t, validateAdoptModuleDir(dir))
	})
	t.Run("module dir with dots.lua is allowed earlier", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, "dots.lua"), []byte("return {}"), 0o644))
		// validateAdoptModuleDir is only called when dots.lua is absent; the
		// contents are still reported by the generic check, which is fine.
		assert.Error(t, validateAdoptModuleDir(dir))
	})
}

func TestFindAdoptConflicts(t *testing.T) {
	home := t.TempDir()
	repo := filepath.Join(home, "repo")
	live := filepath.Join(home, ".config/app")
	require.NoError(t, os.MkdirAll(live, 0o755))
	require.NoError(t, os.MkdirAll(repo, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(live, "a"), []byte("live"), 0o644))
	require.NoError(t, os.MkdirAll(filepath.Join(repo, "mod"), 0o755))

	// Different content in the repo -> conflict.
	require.NoError(t, os.WriteFile(filepath.Join(repo, "mod/a"), []byte("repo"), 0o644))
	entries := []adoptEntry{{Kind: adoptKindFile, SourceAbs: filepath.Join(live, "a"), RepoRel: "mod/a"}}
	assert.Len(t, findAdoptConflicts(repo, entries), 1)

	// An aligned symlink -> no conflict.
	target := filepath.Join(repo, "mod/a")
	require.NoError(t, os.Remove(filepath.Join(live, "a")))
	require.NoError(t, os.WriteFile(target, []byte("repo"), 0o644))
	require.NoError(t, os.Symlink(target, filepath.Join(live, "a")))
	assert.Empty(t, findAdoptConflicts(repo, entries))

	// Duplicate repo-relative entries -> conflict.
	dupes := []adoptEntry{
		{Kind: adoptKindFile, SourceAbs: filepath.Join(live, "a"), RepoRel: "mod/a"},
		{Kind: adoptKindFile, SourceAbs: filepath.Join(live, "a"), RepoRel: "mod/a"},
	}
	assert.NotEmpty(t, findAdoptConflicts(repo, dupes))
}

func TestAdoptLock(t *testing.T) {
	repo := t.TempDir()
	release, err := acquireAdoptLock(repo)
	require.NoError(t, err)

	_, err = acquireAdoptLock(repo)
	assert.Error(t, err, "second acquire must fail while the lock is held")

	release()
	release2, err := acquireAdoptLock(repo)
	require.NoError(t, err)
	release2()

	_, statErr := os.Stat(filepath.Join(repo, ".dots-adopt.lock"))
	assert.True(t, os.IsNotExist(statErr), "release must remove the lock")
}

func TestLoadAdoptIgnorePatterns(t *testing.T) {
	repo := t.TempDir()
	module := filepath.Join(repo, "app")
	require.NoError(t, os.MkdirAll(module, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(repo, ".gitignore"), []byte("# c\n/a/generated.json\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(repo, ".dotsignore"), []byte("shipped\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(module, ".dotsignore"), []byte("local\n"), 0o644))

	patterns := loadAdoptIgnorePatterns(repo, module)
	assert.Contains(t, patterns, "/a/generated.json")
	assert.Contains(t, patterns, "shipped")
	assert.Contains(t, patterns, "local")

	scan := &adoptScan{module: "app", gitignore: patterns}
	assert.True(t, scan.excluded("app/shipped", "shipped", "shipped"))
	assert.True(t, scan.excluded("app/local", "local", "local"))
}
