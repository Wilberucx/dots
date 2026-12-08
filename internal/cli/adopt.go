package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/spf13/cobra"

	"github.com/Wilberucx/dots/internal/config"
	luacfg "github.com/Wilberucx/dots/internal/lua"
	"github.com/Wilberucx/dots/internal/system"
	"github.com/Wilberucx/dots/internal/transaction"
	"github.com/Wilberucx/dots/internal/ui"
	"github.com/Wilberucx/dots/internal/writer"
)

// ─── Adoption model ─────────────────────────────────────────────────────────

const (
	adoptKindFile = "file"
	adoptKindDir  = "dir"

	strategyTo   = "to"
	strategyInto = "into"
)

// adoptEntry is one logical entry that adopt will write into dots.lua.
type adoptEntry struct {
	Kind      string   // adoptKindFile or adoptKindDir
	SourceAbs string   // live path in HOME (or elsewhere)
	RepoRel   string   // slash-separated path inside the module
	DestAbs   string   // absolute destination (usually == SourceAbs)
	Strategy  string   // strategyTo / strategyInto for dirs
	Reason    string   // human-readable strategy explanation
	Children  []string // for dir():into, the authored immediate children to move
}

// adoptScan carries the exclusion rules used while walking a source tree.
type adoptScan struct {
	module    string
	excludes  []string
	gitignore []string
	root      string // source tree root; symlinks must not escape it
}

// luaExpr renders the entry as a dots.lua expression.
func (e adoptEntry) luaExpr(destStr string) string {
	if e.Kind == adoptKindDir {
		return fmt.Sprintf("dir(%q):%s(%q)", e.RepoRel, e.Strategy, destStr)
	}
	return fmt.Sprintf("file(%q, %q)", e.RepoRel, destStr)
}

// ─── Command ────────────────────────────────────────────────────────────────

func init() {
	adoptCmd.RunE = func(cmd *cobra.Command, args []string) error {
		return runAdopt(cmd, args)
	}
}

func runAdopt(cmd *cobra.Command, args []string) error {
	ui.PrintHeader("Adopting Configuration")

	cfg, err := loadConfig()
	if err != nil {
		return err
	}

	dryRun := boolFlag(cmd, "dry-run")
	yes := boolFlag(cmd, "yes")
	as := strings.Trim(stringFlag(cmd, "as"), "/")
	explicitTo := boolFlag(cmd, "to")
	explicitInto := boolFlag(cmd, "into")
	excludes := stringArrayFlag(cmd, "exclude")
	ignorePatterns := stringArrayFlag(cmd, "ignore")

	if explicitTo && explicitInto {
		return fmt.Errorf("--to and --into are mutually exclusive")
	}
	explicitStrategy := ""
	if explicitTo {
		explicitStrategy = strategyTo
	} else if explicitInto {
		explicitStrategy = strategyInto
	}
	if as != "" && len(args) > 1 {
		return fmt.Errorf("--as can only be used with a single path")
	}

	moduleName := stringFlag(cmd, "module")
	if moduleName == "" {
		moduleName = stringFlag(cmd, "name") // legacy alias
	}
	if moduleName == "" {
		moduleName = deriveModuleName(args)
		if !yes && !dryRun {
			moduleName = ui.RunPrompt("Module name:", moduleName)
		}
	}
	// --ignore patterns shape both the .gitignore and this run's exclusions,
	// which is what users expect when pointing at a noisy app tree.
	excludes = append(excludes, ignorePatterns...)
	moduleName = strings.TrimSpace(moduleName)
	if moduleName == "" || moduleName == "." || moduleName == ".." ||
		filepath.Base(moduleName) != moduleName || strings.ContainsAny(moduleName, `/\`) {
		return fmt.Errorf("invalid module name %q (must be a single path segment)", moduleName)
	}

	// Resolve and validate every source path first, so a bad path aborts
	// before anything is touched.
	sources := make([]string, 0, len(args))
	for _, arg := range args {
		abs, err := filepath.Abs(system.ExpandPath(arg))
		if err != nil {
			return fmt.Errorf("resolving %s: %w", arg, err)
		}
		if _, err := os.Stat(abs); err != nil {
			return fmt.Errorf("path does not exist: %s", abs)
		}
		if err := validateAdoptSource(cfg.RepoRoot, abs); err != nil {
			return err
		}
		if !system.IsSafePath(abs) {
			ui.PrintWarning(fmt.Sprintf("%s is outside HOME.", abs))
			if yes {
				return fmt.Errorf("%s is outside HOME; re-run without --yes to confirm", abs)
			}
			if !dryRun && !ui.RunConfirm("Proceed anyway?", false) {
				ui.PrintInfo("Adoption canceled.")
				return nil
			}
		}
		sources = append(sources, abs)
	}

	moduleDir := filepath.Join(cfg.RepoRoot, moduleName)
	luaPath := filepath.Join(moduleDir, "dots.lua")
	yamlPath := filepath.Join(moduleDir, "path.yaml")
	if _, statErr := os.Stat(luaPath); os.IsNotExist(statErr) {
		if _, yErr := os.Stat(yamlPath); yErr == nil {
			return fmt.Errorf("module %q uses legacy path.yaml; run 'dots migrate -m %s' before adopting", moduleName, moduleName)
		}
		if err := validateAdoptModuleDir(moduleDir); err != nil {
			return err
		}
	}

	var existing []luacfg.FileOp
	if _, statErr := os.Stat(luaPath); statErr == nil {
		existing, err = loadAdoptExistingOps(luaPath)
		if err != nil {
			return fmt.Errorf("reading %s: %w", luaPath, err)
		}
	}

	moduleRoot, err := resolveModuleDestRoot(cfg, moduleName, sources, existing)
	if err != nil {
		return err
	}

	scan := &adoptScan{
		module:    moduleName,
		excludes:  excludes,
		gitignore: loadAdoptIgnorePatterns(cfg.RepoRoot, moduleDir),
	}

	var entries []adoptEntry
	for _, src := range sources {
		baseRel, err := repoRelFor(cfg, moduleRoot, src, as, len(sources) == 1)
		if err != nil {
			return err
		}

		fi, err := os.Stat(src)
		if err != nil {
			return err
		}
		scan.root = src

		if !fi.IsDir() {
			entries = append(entries, adoptEntry{
				Kind:      adoptKindFile,
				SourceAbs: src,
				RepoRel:   baseRel,
				DestAbs:   src,
			})
			continue
		}

		// An explicit --to/--into turns the given directory into a single
		// entry instead of expanding its contents.
		if explicitStrategy != "" {
			rel := baseRel
			if rel == "" {
				rel = filepath.Base(src)
			}
			entries = append(entries, buildDirEntry(scan, src, rel, explicitStrategy, "explicit flag"))
			continue
		}

		// A directory that is not the module root is a single unit (e.g.
		// ~/.config/app/mods/leader). The module root itself is expanded so a
		// whole tree can be adopted in one shot; a flat root is still a unit.
		if filepath.Clean(src) != filepath.Clean(moduleRoot) || !hasAuthoredSubdir(scan, src, baseRel) {
			rel := baseRel
			if rel == "" {
				rel = filepath.Base(src)
			}
			strategy, reason := detectDirStrategy(scan, src, rel)
			entries = append(entries, buildDirEntry(scan, src, rel, strategy, reason))
			continue
		}

		entries = append(entries, scanTree(scan, src, baseRel, cfg.HomeDir)...)
	}

	if len(entries) == 0 {
		ui.PrintWarning("Nothing to adopt after exclusions.")
		return nil
	}

	// ── Plan ──────────────────────────────────────────────────────────
	ui.PrintInfo(fmt.Sprintf("Module: %s  →  %s", moduleName, moduleDir))
	for _, e := range entries {
		destStr := writer.DestinationStr(e.DestAbs, cfg.HomeDir)
		line := e.luaExpr(destStr)
		if e.Reason != "" {
			line += "  (" + e.Reason + ")"
		}
		ui.PrintTreeItem("•", line, "")
	}

	missing := missingAdoptEntries(existing, entries, cfg.HomeDir)
	if len(missing) == 0 && !dryRun {
		ui.PrintInfo("All entries already declared in dots.lua.")
	}

	// Preflight every entry before touching the filesystem, so a conflict
	// aborts with nothing moved instead of relying on rollback.
	conflicts := findAdoptConflicts(moduleDir, entries)
	for _, c := range conflicts {
		ui.PrintError(c)
	}

	if dryRun {
		ui.PrintInfo("[DRY] No files were moved and no config was written.")
		for _, e := range missing {
			ui.PrintInfo(fmt.Sprintf("[DRY] Would add %s", e.luaExpr(writer.DestinationStr(e.DestAbs, cfg.HomeDir))))
		}
		if len(conflicts) > 0 {
			ui.PrintWarning(fmt.Sprintf("[DRY] %d conflict(s) would abort the real run.", len(conflicts)))
		}
		return nil
	}
	if len(conflicts) > 0 {
		return fmt.Errorf("%d conflict(s) found; nothing was changed", len(conflicts))
	}

	release, err := acquireAdoptLock(cfg.RepoRoot)
	if err != nil {
		return err
	}
	defer release()

	tx := &transaction.TransactionLog{}
	defer func() {
		if err != nil {
			tx.Rollback()
		}
	}()

	if err := applyAdoptEntries(cfg, moduleDir, entries, tx); err != nil {
		tx.Rollback()
		return err
	}

	if len(missing) > 0 {
		if err := os.MkdirAll(moduleDir, 0o755); err != nil {
			tx.Rollback()
			return fmt.Errorf("creating module directory: %w", err)
		}
		if err := writeAdoptConfig(luaPath, missing, cfg.HomeDir); err != nil {
			tx.Rollback()
			return fmt.Errorf("writing dots.lua: %w", err)
		}
	}

	if len(ignorePatterns) > 0 {
		if err := appendGitignore(filepath.Join(cfg.RepoRoot, ".gitignore"), ignorePatterns); err != nil {
			tx.Rollback()
			return fmt.Errorf("updating .gitignore: %w", err)
		}
	}

	tx.Commit()
	if len(missing) == 0 {
		ui.PrintSuccess(fmt.Sprintf("Module %q is already up to date (%d entries).", moduleName, len(entries)))
	} else {
		ui.PrintSuccess(fmt.Sprintf("Adopted %d new entr%s into module %q (%d total listed)",
			len(missing), pluralY(len(missing)), moduleName, len(entries)))
	}
	ui.PrintInfo(fmt.Sprintf("Run 'dots link -m %s' to verify symlinks.", moduleName))
	return nil
}

func pluralY(n int) string {
	if n == 1 {
		return "y"
	}
	return "ies"
}

// ─── Planning helpers ───────────────────────────────────────────────────────

// deriveModuleName picks a sensible non-interactive default module name.
func deriveModuleName(args []string) string {
	if len(args) == 0 {
		return ""
	}
	base := filepath.Base(filepath.Clean(args[0]))
	if len(args) > 1 {
		// Prefer the common parent directory name.
		parent := filepath.Dir(args[0])
		for _, a := range args[1:] {
			parent = commonPath(parent, filepath.Dir(a))
		}
		if parent != "." && parent != string(filepath.Separator) {
			base = filepath.Base(parent)
		}
	}
	if len(base) > 0 {
		runes := []rune(base)
		runes[0] = unicode.ToUpper(runes[0])
		base = string(runes)
	}
	return base
}

// loadAdoptExistingOps parses a module's dots.lua into file operations.
func loadAdoptExistingOps(luaPath string) ([]luacfg.FileOp, error) {
	vm := luacfg.NewLuaVM()
	defer vm.Close()
	mc, err := vm.LoadModuleConfig(luaPath)
	if err != nil {
		return nil, err
	}
	return mc.Files, nil
}

// resolveModuleDestRoot finds the directory that the module maps to.
func resolveModuleDestRoot(cfg *config.DotsConfig, moduleName string, sources []string, existing []luacfg.FileOp) (string, error) {
	root := commonDestRoot(existing, cfg.HomeDir)
	if root != "" {
		return root, nil
	}
	if len(sources) == 1 {
		fi, err := os.Stat(sources[0])
		if err != nil {
			return "", err
		}
		if fi.IsDir() {
			return filepath.Clean(sources[0]), nil
		}
		return filepath.Dir(sources[0]), nil
	}
	root = filepath.Dir(sources[0])
	for _, s := range sources[1:] {
		root = commonPath(root, filepath.Dir(s))
	}
	return root, nil
}

// repoRelFor computes the module-relative path for a source path.
func repoRelFor(cfg *config.DotsConfig, moduleRoot, source, as string, single bool) (string, error) {
	if as != "" && single {
		return filepath.ToSlash(as), nil
	}
	rel, err := filepath.Rel(moduleRoot, source)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		if single {
			return filepath.Base(source), nil
		}
		return "", fmt.Errorf("%s is outside the module root %s; use --as to place it explicitly", source, moduleRoot)
	}
	if rel == "." {
		return "", nil
	}
	return filepath.ToSlash(rel), nil
}

// commonDestRoot returns the deepest directory shared by existing destinations.
func commonDestRoot(ops []luacfg.FileOp, home string) string {
	var dirs []string
	for _, op := range ops {
		if op.Destination == "" {
			continue
		}
		d := filepath.Clean(expandAdoptDest(op.Destination, home))
		if op.Type == luacfg.FileOpFile {
			d = filepath.Dir(d)
		}
		dirs = append(dirs, d)
	}
	if len(dirs) == 0 {
		return ""
	}
	common := dirs[0]
	for _, d := range dirs[1:] {
		common = commonPath(common, d)
	}
	return common
}

// buildDirEntry creates a directory entry with a resolved strategy.
func buildDirEntry(scan *adoptScan, abs, rel, strategy, reason string) adoptEntry {
	e := adoptEntry{
		Kind:      adoptKindDir,
		SourceAbs: abs,
		RepoRel:   rel,
		DestAbs:   abs,
		Strategy:  strategy,
		Reason:    reason,
	}
	if strategy == strategyInto {
		e.Children = authoredChildren(scan, abs, rel)
	}
	return e
}

// scanTree expands a directory into file and directory entries.
//
// A directory whose authored children are all directories is treated as a
// container: each child becomes a unit (one dir() entry). Otherwise children
// are expanded: plain files become file() entries and subdirectories recurse.
func scanTree(scan *adoptScan, dir, relBase string, home string) []adoptEntry {
	names, authoredDirs, allDirs := listAuthored(scan, dir, relBase)
	if len(names) == 0 {
		return nil
	}
	var entries []adoptEntry
	for _, name := range names {
		abs := filepath.Join(dir, name)
		rel := joinRel(relBase, name)
		isDir := authoredDirs[name]
		if !isDir {
			entries = append(entries, adoptEntry{
				Kind:      adoptKindFile,
				SourceAbs: abs,
				RepoRel:   rel,
				DestAbs:   abs,
			})
			continue
		}
		if allDirs {
			strategy, reason := detectDirStrategy(scan, abs, rel)
			entries = append(entries, buildDirEntry(scan, abs, rel, strategy, reason))
			continue
		}
		// Do not follow a container symlink that escapes the source tree.
		if fi, err := os.Lstat(abs); err == nil && fi.Mode()&os.ModeSymlink != 0 {
			resolved, evalErr := filepath.EvalSymlinks(abs)
			if evalErr != nil || scan.root == "" || !hasPathPrefix(filepath.Clean(resolved), filepath.Clean(scan.root)) {
				ui.PrintWarning(fmt.Sprintf("skipping symlink outside the source tree: %s", abs))
				continue
			}
		}
		entries = append(entries, scanTree(scan, abs, rel, home)...)
	}
	return entries
}

// listAuthored lists non-excluded children. authoredDirs marks directory
// children; allDirs reports whether every authored child is a directory.
func listAuthored(scan *adoptScan, dir, relBase string) ([]string, map[string]bool, bool) {
	dirEntries, err := os.ReadDir(dir)
	if err != nil {
		return nil, nil, false
	}
	names := make([]string, 0, len(dirEntries))
	dirs := make(map[string]bool, len(dirEntries))
	allDirs := true
	for _, de := range dirEntries {
		name := de.Name()
		rel := joinRel(relBase, name)
		if scan.excluded(scan.module+"/"+rel, rel, name) {
			continue
		}
		names = append(names, name)
		isDir := de.IsDir()
		if !isDir && de.Type()&os.ModeSymlink != 0 {
			// Already-adopted symlinks may point at directories; stat the
			// target so a rerun classifies them like the first pass did.
			if fi, statErr := os.Stat(filepath.Join(dir, name)); statErr == nil {
				isDir = fi.IsDir()
			}
		}
		dirs[name] = isDir
		if !isDir {
			allDirs = false
		}
	}
	return names, dirs, allDirs
}

// hasAuthoredSubdir reports whether a directory has at least one non-excluded
// child directory.
func hasAuthoredSubdir(scan *adoptScan, dir, relBase string) bool {
	names, dirs, _ := listAuthored(scan, dir, relBase)
	for _, name := range names {
		if dirs[name] {
			return true
		}
	}
	return false
}

// authoredChildren returns the immediate non-excluded children of a
// directory unit, in a stable order.
func authoredChildren(scan *adoptScan, dir, relBase string) []string {
	names, _, _ := listAuthored(scan, dir, relBase)
	sort.Strings(names)
	return names
}

func joinRel(base, name string) string {
	if base == "" {
		return name
	}
	return base + "/" + name
}

var siblingImportRE = regexp.MustCompile(`(?m)(?:from\s*|import\s*|require\(\s*)['"]\./[^'"]+['"]`)

// detectDirStrategy chooses between dir():to and dir():into.
func detectDirStrategy(scan *adoptScan, abs, rel string) (string, string) {
	// Already-adopted entries are symlinks; inspect the real directory so a
	// rerun yields the same strategy as the first pass.
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		abs = resolved
	}
	if hasSiblingImport(abs) {
		return strategyTo, "relative sibling import requires a real directory"
	}
	if hasGeneratedChildren(scan, abs, rel) {
		return strategyInto, "destination holds runtime/generated files; link authored children only"
	}
	return strategyTo, "self-contained directory"
}

// hasSiblingImport reports whether any JS/TS module in the tree imports a
// relative sibling file. Some hosts reject symlinked relative imports, so the
// whole directory must be linked with dir():to.
func hasSiblingImport(dir string) bool {
	found := false
	_ = filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil || found || d.IsDir() {
			return nil
		}
		switch strings.ToLower(filepath.Ext(path)) {
		case ".js", ".mjs", ".cjs", ".ts", ".jsx", ".tsx":
		default:
			return nil
		}
		data, rErr := os.ReadFile(path)
		if rErr != nil {
			return nil
		}
		if siblingImportRE.Match(data) {
			found = true
		}
		return nil
	})
	return found
}

// hasGeneratedChildren reports whether the directory holds entries that are
// excluded (generated at runtime, backups, or gitignored).
func hasGeneratedChildren(scan *adoptScan, dir, rel string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, de := range entries {
		name := de.Name()
		childRel := joinRel(rel, name)
		if scan.excluded(scan.module+"/"+childRel, childRel, name) {
			return true
		}
	}
	return false
}

// ─── Exclusions ─────────────────────────────────────────────────────────────

var defaultExcludePatterns = []string{"*.orig", "*.bak", "*.bak-*", ".git"}

// excluded matches a path against default, user and gitignore patterns.
// repoPath is module-relative (e.g. "herdr-app/mods/x"), rel is relative to
// the adopted root (e.g. "mods/x") and base is the file name.
func (s *adoptScan) excluded(repoPath, rel, base string) bool {
	for _, pat := range defaultExcludePatterns {
		if matchGlob(pat, base) || matchGlob(pat, rel) {
			return true
		}
	}
	for _, pat := range s.excludes {
		pat = strings.TrimSpace(pat)
		if pat == "" {
			continue
		}
		trimmed := strings.Trim(pat, "/")
		if matchGlob(pat, rel) || matchGlob(pat, base) || matchGlob(pat, repoPath) ||
			matchGlob(trimmed, rel) || matchGlob(trimmed, base) || matchGlob(trimmed, repoPath) {
			return true
		}
	}
	for _, pat := range s.gitignore {
		if matchGitignore(pat, repoPath) {
			return true
		}
	}
	return false
}

// loadAdoptIgnorePatterns collects ignore files: the repo .gitignore, an
// optional repo-level .dotsignore, and an optional module-level .dotsignore.
// .dotsignore is the generic way to keep shipped/generated files out of
// adoption without hardcoding any application's names.
func loadAdoptIgnorePatterns(repoRoot, moduleDir string) []string {
	var patterns []string
	patterns = append(patterns, readIgnoreFile(filepath.Join(repoRoot, ".gitignore"))...)
	patterns = append(patterns, readIgnoreFile(filepath.Join(repoRoot, ".dotsignore"))...)

	// Module-level patterns are relative to the module directory.
	moduleName := filepath.Base(moduleDir)
	for _, p := range readIgnoreFile(filepath.Join(moduleDir, ".dotsignore")) {
		if !strings.HasPrefix(p, "/") && strings.Contains(p, "/") {
			p = moduleName + "/" + p
		}
		patterns = append(patterns, p)
	}
	return patterns
}

func readIgnoreFile(path string) []string {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var patterns []string
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "!") {
			continue
		}
		patterns = append(patterns, line)
	}
	return patterns
}

// loadGitignorePatterns reads .gitignore at the repo root.
func loadGitignorePatterns(repoRoot string) []string {
	return readIgnoreFile(filepath.Join(repoRoot, ".gitignore"))
}

// matchGitignore matches a repo-relative path against one gitignore pattern.
// Supports leading "/", "*", "**" and "?".
func matchGitignore(pattern, path string) bool {
	pattern = strings.TrimSuffix(strings.TrimSpace(pattern), "/")
	if pattern == "" {
		return false
	}
	path = filepath.ToSlash(path)
	anchored := strings.HasPrefix(pattern, "/")
	pattern = strings.TrimPrefix(pattern, "/")

	// A pattern without a slash matches a base name at any depth.
	if !anchored && !strings.Contains(pattern, "/") {
		return matchGlob(pattern, filepath.Base(path))
	}
	return matchGlob(pattern, path)
}

// matchGlob is a small glob matcher where "*" does not cross "/" and "**" does.
func matchGlob(pattern, path string) bool {
	re, err := regexp.Compile(globToRegex(pattern))
	if err != nil {
		return false
	}
	return re.MatchString(path)
}

func globToRegex(pattern string) string {
	var b strings.Builder
	b.WriteString("^")
	for i := 0; i < len(pattern); i++ {
		c := pattern[i]
		switch c {
		case '*':
			if i+1 < len(pattern) && pattern[i+1] == '*' {
				b.WriteString(".*")
				i++
			} else {
				b.WriteString("[^/]*")
			}
		case '?':
			b.WriteString("[^/]")
		case '.', '+', '(', ')', '|', '^', '$', '{', '}', '[', ']', '\\':
			b.WriteByte('\\')
			b.WriteByte(c)
		default:
			b.WriteByte(c)
		}
	}
	b.WriteString("$")
	return b.String()
}

// ─── Merging ────────────────────────────────────────────────────────────────

// missingAdoptEntries returns wanted entries not already declared.
func missingAdoptEntries(existing []luacfg.FileOp, wanted []adoptEntry, home string) []adoptEntry {
	var out []adoptEntry
	for _, w := range wanted {
		if adoptEntryDeclared(existing, w, home) {
			continue
		}
		out = append(out, w)
	}
	return out
}

func adoptEntryDeclared(existing []luacfg.FileOp, w adoptEntry, home string) bool {
	dest := filepath.Clean(w.DestAbs)
	for _, op := range existing {
		if op.Source != w.RepoRel {
			continue
		}
		if filepath.Clean(expandAdoptDest(op.Destination, home)) != dest {
			continue
		}
		if w.Kind == adoptKindDir {
			if w.Strategy == strategyTo && op.Type == luacfg.FileOpDirTo {
				return true
			}
			if w.Strategy == strategyInto && op.Type == luacfg.FileOpDirInto {
				return true
			}
			continue
		}
		if op.Type == luacfg.FileOpFile {
			return true
		}
	}
	return false
}

// expandAdoptDest expands ~ and environment variables using the given home
// directory, so comparisons do not depend on the process environment.
func expandAdoptDest(dest, home string) string {
	if strings.HasPrefix(dest, "~") {
		dest = home + dest[1:]
	}
	return os.ExpandEnv(dest)
}

// writeAdoptConfig appends the missing entries to dots.lua, creating the file
// with dots' standard style when needed.
func writeAdoptConfig(luaPath string, entries []adoptEntry, home string) error {
	exprs := make([]string, 0, len(entries))
	for _, e := range entries {
		exprs = append(exprs, e.luaExpr(writer.DestinationStr(e.DestAbs, home)))
	}
	if _, err := os.Stat(luaPath); os.IsNotExist(err) {
		var b strings.Builder
		b.WriteString("return {\n")
		b.WriteString("  type = \"minimal\",\n")
		b.WriteString("  files = {\n")
		for _, expr := range exprs {
			fmt.Fprintf(&b, "    %s,\n", expr)
		}
		b.WriteString("  },\n")
		b.WriteString("}\n")
		return atomicWriteFile(luaPath, []byte(b.String()), 0o644)
	}
	for _, expr := range exprs {
		if err := appendLuaFileExpr(luaPath, expr); err != nil {
			return err
		}
	}
	return nil
}

// appendLuaFileExpr appends a raw Lua files entry. Unlike appendLuaFileEntry it
// accepts a fully rendered expression such as `dir("x"):into("~/y")`.
func appendLuaFileExpr(luaPath, expr string) error {
	data, err := os.ReadFile(luaPath)
	if err != nil {
		return err
	}
	content := string(data)

	lastBrace := lastIndexOutsideString(content, "}")
	if lastBrace < 0 {
		return fmt.Errorf("cannot parse dots.lua: no closing brace found")
	}

	filesSectionIdx := indexOutsideString(content, "files =")
	if filesSectionIdx < 0 {
		filesSection := fmt.Sprintf("  files = {\n    %s,\n  },\n", expr)
		before := strings.TrimRight(content[:lastBrace], " \t\r\n")
		return atomicWriteFile(luaPath, []byte(before+"\n"+filesSection+content[lastBrace:]), 0o644)
	}

	afterEquals := filesSectionIdx + len("files =")
	openBraceIdx := strings.IndexByte(content[afterEquals:], '{')
	if openBraceIdx < 0 {
		return fmt.Errorf("cannot parse dots.lua: files section malformed (no opening brace)")
	}
	gap := content[afterEquals : afterEquals+openBraceIdx]
	for _, c := range gap {
		if c != ' ' && c != '\t' && c != '\n' && c != '\r' {
			return fmt.Errorf("cannot parse dots.lua: unexpected content between 'files =' and '{': %q", gap)
		}
	}
	openBraceIdx += afterEquals

	closeBraceIdx := findMatchingBrace(content, openBraceIdx)
	if closeBraceIdx < 0 {
		return fmt.Errorf("cannot parse dots.lua: files section not properly closed")
	}

	lineStart := closeBraceIdx
	for lineStart > 0 && content[lineStart-1] != '\n' {
		lineStart--
	}
	closingIndent := content[lineStart:closeBraceIdx]
	entryIndent := closingIndent + "  "

	newContent := content[:lineStart] + entryIndent + expr + ",\n" + closingIndent + content[closeBraceIdx:]
	return atomicWriteFile(luaPath, []byte(newContent), 0o644)
}

// ─── Execution ──────────────────────────────────────────────────────────────

// applyAdoptEntries moves sources into the repo and creates symlinks,
// transactionally.
func applyAdoptEntries(cfg *config.DotsConfig, moduleDir string, entries []adoptEntry, tx *transaction.TransactionLog) error {
	for _, e := range entries {
		target := filepath.Join(moduleDir, filepath.FromSlash(e.RepoRel))
		switch {
		case e.Kind == adoptKindFile:
			if err := adoptFile(e.SourceAbs, target, tx); err != nil {
				return err
			}
		case e.Strategy == strategyInto:
			if err := adoptDirInto(e.SourceAbs, target, e.Children, tx); err != nil {
				return err
			}
		default:
			if err := adoptDirTo(e.SourceAbs, target, tx); err != nil {
				return err
			}
		}
	}
	return nil
}

func adoptFile(src, target string, tx *transaction.TransactionLog) error {
	if isAdoptSymlink(src, target) {
		return nil
	}
	if _, err := os.Lstat(src); err != nil {
		return fmt.Errorf("source disappeared: %s", src)
	}
	if _, err := os.Lstat(target); err == nil {
		// Repo already has this file. If identical, replace the live copy with
		// a symlink; otherwise refuse to clobber.
		same, cmpErr := sameContent(src, target)
		if cmpErr != nil || !same {
			return fmt.Errorf("%s already exists in repo with different content", target)
		}
		if err := tx.Unlink(src); err != nil {
			return err
		}
		return ensureSymlink(src, target, tx)
	}
	if err := tx.Move(src, target); err != nil {
		return fmt.Errorf("moving %s into repo: %w", src, err)
	}
	return ensureSymlink(src, target, tx)
}

func adoptDirTo(src, target string, tx *transaction.TransactionLog) error {
	if isAdoptSymlink(src, target) {
		return nil
	}
	if _, err := os.Lstat(target); err == nil {
		return fmt.Errorf("%s already exists in repo; refusing to merge directories (use --into)", target)
	}
	if err := tx.Move(src, target); err != nil {
		return fmt.Errorf("moving directory %s into repo: %w", src, err)
	}
	return ensureSymlink(src, target, tx)
}

func adoptDirInto(src, target string, children []string, tx *transaction.TransactionLog) error {
	if fi, err := os.Lstat(src); err == nil && fi.Mode()&os.ModeSymlink != 0 {
		// Already a symlinked directory: nothing to expand.
		return nil
	}
	if err := tx.Mkdir(target); err != nil {
		return fmt.Errorf("creating %s: %w", target, err)
	}
	for _, name := range children {
		childSrc := filepath.Join(src, name)
		childTarget := filepath.Join(target, name)
		if isAdoptSymlink(childSrc, childTarget) {
			continue
		}
		if _, err := os.Lstat(childTarget); err == nil {
			same, cmpErr := sameContent(childSrc, childTarget)
			if cmpErr != nil || !same {
				return fmt.Errorf("%s already exists in repo with different content", childTarget)
			}
			if err := tx.Unlink(childSrc); err != nil {
				return err
			}
			if err := ensureSymlink(childSrc, childTarget, tx); err != nil {
				return err
			}
			continue
		}
		if err := tx.Move(childSrc, childTarget); err != nil {
			return fmt.Errorf("moving %s into repo: %w", childSrc, err)
		}
		if err := ensureSymlink(childSrc, childTarget, tx); err != nil {
			return err
		}
	}
	return nil
}

// ensureSymlink makes dest point at target, backing up any existing entry.
func ensureSymlink(dest, target string, tx *transaction.TransactionLog) error {
	if isAdoptSymlink(dest, target) {
		return nil
	}
	if _, err := os.Lstat(dest); err == nil {
		backup := dest + ".orig"
		for i := 1; ; i++ {
			if _, statErr := os.Lstat(backup); os.IsNotExist(statErr) {
				break
			}
			backup = fmt.Sprintf("%s.orig.%d", dest, i)
		}
		if err := tx.Backup(dest, backup); err != nil {
			return err
		}
		ui.PrintInfo(fmt.Sprintf("Backed up %s → %s", dest, backup))
	}
	return tx.Symlink(dest, target)
}

func isAdoptSymlink(path, target string) bool {
	fi, err := os.Lstat(path)
	if err != nil || fi.Mode()&os.ModeSymlink == 0 {
		return false
	}
	link, err := os.Readlink(path)
	if err != nil {
		return false
	}
	if !filepath.IsAbs(link) {
		link = filepath.Join(filepath.Dir(path), link)
	}
	link = filepath.Clean(link)
	return link == filepath.Clean(target)
}

func sameContent(a, b string) (bool, error) {
	fa, err := os.Stat(a)
	if err != nil {
		return false, err
	}
	fb, err := os.Stat(b)
	if err != nil {
		return false, err
	}
	if fa.IsDir() || fb.IsDir() {
		// Never treat directories as interchangeable by content; linking over
		// an existing directory requires an explicit decision.
		return false, nil
	}
	if fa.Size() != fb.Size() {
		return false, nil
	}
	da, err := os.ReadFile(a)
	if err != nil {
		return false, err
	}
	db, err := os.ReadFile(b)
	if err != nil {
		return false, err
	}
	return string(da) == string(db), nil
}

// appendGitignore appends patterns that are not already present.
func appendGitignore(path string, patterns []string) error {
	existing := ""
	if data, err := os.ReadFile(path); err == nil {
		existing = string(data)
	}
	lines := make(map[string]bool)
	for _, line := range strings.Split(existing, "\n") {
		lines[strings.TrimSpace(line)] = true
	}
	var toAdd []string
	for _, p := range patterns {
		p = strings.TrimSpace(p)
		if p == "" || lines[p] {
			continue
		}
		lines[p] = true
		toAdd = append(toAdd, p)
	}
	if len(toAdd) == 0 {
		return nil
	}
	var b strings.Builder
	b.WriteString(existing)
	if existing != "" && !strings.HasSuffix(existing, "\n") {
		b.WriteString("\n")
	}
	for _, p := range toAdd {
		b.WriteString(p)
		b.WriteString("\n")
	}
	return atomicWriteFile(path, []byte(b.String()), 0o644)
}

// atomicWriteFile writes to a temp file in the same directory, then renames,
// so a crash never leaves a half-written config behind.
func atomicWriteFile(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func() { _ = os.Remove(tmpName) }
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		cleanup()
		return err
	}
	return nil
}

// ─── Safety ─────────────────────────────────────────────────────────────────

// validateAdoptSource refuses paths that overlap the repository. Adopting the
// repo itself, something inside it, or a parent of it would move managed files
// into themselves.
func validateAdoptSource(repoRoot, src string) error {
	repo := filepath.Clean(repoRoot)
	src = filepath.Clean(src)
	if resolved, err := filepath.EvalSymlinks(repo); err == nil {
		repo = resolved
	}
	if resolved, err := filepath.EvalSymlinks(src); err == nil {
		src = resolved
	}
	if src == repo {
		return fmt.Errorf("refusing to adopt the repository root %s", repo)
	}
	if hasPathPrefix(src, repo) {
		return fmt.Errorf("refusing to adopt %s: it is inside the repository", src)
	}
	if hasPathPrefix(repo, src) {
		return fmt.Errorf("refusing to adopt %s: it contains the repository %s", src, repo)
	}
	return nil
}

// validateAdoptModuleDir refuses to reuse an existing, non-module directory as
// a module: it likely holds unrelated files.
func validateAdoptModuleDir(moduleDir string) error {
	fi, err := os.Stat(moduleDir)
	if err != nil || !fi.IsDir() {
		return nil
	}
	entries, err := os.ReadDir(moduleDir)
	if err != nil {
		return err
	}
	if len(entries) > 0 {
		return fmt.Errorf("%s exists but is not a module (no dots.lua); choose another module name", moduleDir)
	}
	return nil
}

// findAdoptConflicts lists entries that cannot be applied without overwriting
// content. It is a read-only preflight.
func findAdoptConflicts(moduleDir string, entries []adoptEntry) []string {
	var conflicts []string
	seenRepo := make(map[string]bool)
	for _, e := range entries {
		if seenRepo[e.RepoRel] {
			conflicts = append(conflicts, fmt.Sprintf("duplicate entry for %q", e.RepoRel))
		}
		seenRepo[e.RepoRel] = true

		target := filepath.Join(moduleDir, filepath.FromSlash(e.RepoRel))
		switch {
		case e.Kind == adoptKindFile:
			if conflict := fileConflict(e.SourceAbs, target); conflict != "" {
				conflicts = append(conflicts, conflict)
			}
		case e.Strategy == strategyInto:
			for _, name := range e.Children {
				if conflict := fileConflict(filepath.Join(e.SourceAbs, name), filepath.Join(target, name)); conflict != "" {
					conflicts = append(conflicts, conflict)
				}
			}
		default:
			if isAdoptSymlink(e.SourceAbs, target) {
				continue
			}
			if _, err := os.Lstat(target); err == nil {
				conflicts = append(conflicts, fmt.Sprintf("repository already has directory %s and %s is not linked to it", target, e.SourceAbs))
			}
		}
	}
	return conflicts
}

// fileConflict reports a conflict when the repo target exists, differs, and
// the live path is not already a symlink to it.
func fileConflict(src, target string) string {
	if isAdoptSymlink(src, target) {
		return ""
	}
	if _, err := os.Lstat(target); err != nil {
		return ""
	}
	same, cmpErr := sameContent(src, target)
	if cmpErr != nil || !same {
		return fmt.Sprintf("%s already exists in the repo with different content", target)
	}
	return ""
}

// acquireAdoptLock serializes adopt runs against the same repository. The lock
// is a plain file with a timestamp; a stale lock (older than 10 minutes) is
// reclaimed so an interrupted run cannot block forever.
func acquireAdoptLock(repoRoot string) (func(), error) {
	lockPath := filepath.Join(repoRoot, ".dots-adopt.lock")
	const staleAfter = 10 * time.Minute

	for attempt := 0; attempt < 2; attempt++ {
		f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err == nil {
			fmt.Fprintf(f, "pid=%d\nstarted=%s\n", os.Getpid(), time.Now().Format(time.RFC3339))
			_ = f.Close()
			return func() { _ = os.Remove(lockPath) }, nil
		}
		if !os.IsExist(err) {
			return nil, fmt.Errorf("creating adopt lock: %w", err)
		}
		fi, statErr := os.Stat(lockPath)
		if statErr != nil || time.Since(fi.ModTime()) > staleAfter {
			_ = os.Remove(lockPath)
			continue
		}
		return nil, fmt.Errorf("another adopt is running (lock: %s); remove it if that is not true", lockPath)
	}
	return nil, fmt.Errorf("could not acquire adopt lock %s", lockPath)
}

// ─── Misc helpers ───────────────────────────────────────────────────────────

// Path helpers ────────────────────────────────────────────────────────────

func commonPath(a, b string) string {
	a = filepath.Clean(a)
	b = filepath.Clean(b)
	for {
		if a == b || hasPathPrefix(b, a) {
			return a
		}
		parent := filepath.Dir(a)
		if parent == a {
			return a
		}
		a = parent
	}
}

func hasPathPrefix(path, prefix string) bool {
	if path == prefix {
		return true
	}
	prefix = strings.TrimSuffix(prefix, string(filepath.Separator))
	return strings.HasPrefix(path, prefix+string(filepath.Separator))
}

// ─── Lua parsing helpers (also used by module_writer tests) ─────────────────

// appendLuaFileEntry adds a file() entry to an existing dots.lua file.
func appendLuaFileEntry(luaPath, source, destination string) error {
	return appendLuaFileExpr(luaPath, fmt.Sprintf("file(%q, %q)", source, destination))
}

// indexOutsideString finds the first occurrence of substr in s, ignoring occurrences inside strings.
func indexOutsideString(s, substr string) int {
	inString := false
	strChar := byte(0)
	for i := 0; i < len(s); i++ {
		if inString {
			if s[i] == strChar && (i == 0 || s[i-1] != '\\') {
				inString = false
			}
			continue
		}
		if s[i] == '"' || s[i] == '\'' {
			inString = true
			strChar = s[i]
			continue
		}
		if i+len(substr) <= len(s) && s[i:i+len(substr)] == substr {
			return i
		}
	}
	return -1
}

// lastIndexOutsideString finds the last occurrence of substr in s, ignoring occurrences inside strings.
func lastIndexOutsideString(s, substr string) int {
	inString := false
	strChar := byte(0)
	lastIdx := -1
	for i := 0; i < len(s); i++ {
		if inString {
			if s[i] == strChar && (i == 0 || s[i-1] != '\\') {
				inString = false
			}
			continue
		}
		if s[i] == '"' || s[i] == '\'' {
			inString = true
			strChar = s[i]
			continue
		}
		if i+len(substr) <= len(s) && s[i:i+len(substr)] == substr {
			lastIdx = i
		}
	}
	return lastIdx
}

// findMatchingBrace finds the position of the matching closing brace for the
// opening brace '{' at openPos. It respects string literals and nested braces.
func findMatchingBrace(s string, openPos int) int {
	if openPos < 0 || openPos >= len(s) || s[openPos] != '{' {
		return -1
	}

	depth := 1
	inString := false
	strChar := byte(0)

	for i := openPos + 1; i < len(s); i++ {
		if inString {
			if s[i] == strChar && (i == 0 || s[i-1] != '\\') {
				inString = false
			}
			continue
		}
		if s[i] == '"' || s[i] == '\'' {
			inString = true
			strChar = s[i]
			continue
		}
		if s[i] == '{' {
			depth++
			continue
		}
		if s[i] == '}' {
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}
