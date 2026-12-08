package agents

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// TestPathEnvRunsOnlyItsCommands: with PINKY_AGENTS_PATH, the app's tests
// find agents' commands only in its folders, and run no other command,
// such as open, which would open the person's real Claude Desktop.
func TestPathEnvRunsOnlyItsCommands(t *testing.T) {
	root := t.TempDir()
	bin := filepath.Join(root, "bin")
	t.Setenv(PathEnv, bin)
	e := SystemEnv()
	if got := e.Path(); !slices.Equal(got, []string{bin}) {
		t.Errorf("search path %q, want %q", got, bin)
	}
	// None of these commands is anywhere, so that a broken check runs
	// nothing either: the first two are refused before they are looked
	// for, the last is looked for.
	ctx := context.Background()
	for _, name := range []string{filepath.Join(root, "elsewhere", "pinky-no-such-command"), "pinky-no-such-command"} {
		if _, err := e.Run(ctx, name); err == nil || !strings.Contains(err.Error(), PathEnv) {
			t.Errorf("%s, outside %s: %v", name, PathEnv, err)
		}
	}
	if _, err := e.Run(ctx, filepath.Join(bin, "pinky-no-such-command")); err == nil || strings.Contains(err.Error(), PathEnv) {
		t.Errorf("a command in %s: %v", PathEnv, err)
	}
}

// TestUsualDirsOrdersNodeVersionsNewestFirst: nvm and fnm keep a folder per
// Node version, and the newest version's commands come first on the search
// path, by version number: v20.18.0 before v20.9.0, and v8 last, though by
// name v8 comes after v18 and v20.9.0 after v20.18.0.
func TestUsualDirsOrdersNodeVersionsNewestFirst(t *testing.T) {
	versions := []string{"v8.17.0", "v18.20.4", "v20.9.0", "v20.18.0", "v22.12.0"}
	want := []string{"v22.12.0", "v20.18.0", "v20.9.0", "v18.20.4", "v8.17.0"}
	for _, tc := range []struct {
		name string
		root []string // under home: where the manager keeps its version folders
		bin  []string // under a version folder
	}{
		{"nvm", []string{".nvm", "versions", "node"}, []string{"bin"}},
		{"fnm", []string{".fnm", "node-versions"}, []string{"installation", "bin"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			root := filepath.Join(append([]string{home}, tc.root...)...)
			for _, v := range versions {
				if err := os.MkdirAll(filepath.Join(append([]string{root, v}, tc.bin...)...), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			e := &Env{GOOS: "linux", Home: home}
			var got []string
			for _, d := range usualDirs(e) {
				if rel, err := filepath.Rel(root, d); err == nil && !strings.HasPrefix(rel, "..") {
					got = append(got, strings.Split(filepath.ToSlash(rel), "/")[0])
				}
			}
			if !slices.Equal(got, want) {
				t.Errorf("versions in order %q, want %q", got, want)
			}
		})
	}
}

// TestCompareNodeVersions: versions compare by number, a release is newer
// than its prerelease, and a folder that is no version is older than any.
func TestCompareNodeVersions(t *testing.T) {
	for _, tc := range []struct{ newer, older string }{
		{"v20.18.0", "v20.9.0"},
		{"v20.9.0", "v18.20.4"},
		{"v18.20.4", "v8.17.0"},
		{"v22", "v20.18.0"},
		{"v22.0.0", "v22.0.0-rc.1"},
		{"v8.17.0", "lts"},
	} {
		if got := compareNodeVersions(tc.newer, tc.older); got <= 0 {
			t.Errorf("compareNodeVersions(%q, %q) = %d, want > 0", tc.newer, tc.older, got)
		}
		if got := compareNodeVersions(tc.older, tc.newer); got >= 0 {
			t.Errorf("compareNodeVersions(%q, %q) = %d, want < 0", tc.older, tc.newer, got)
		}
	}
	if got := compareNodeVersions("v20.18.0", "v20.18.0"); got != 0 {
		t.Errorf("the same version: %d, want 0", got)
	}
}
