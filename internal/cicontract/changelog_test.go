// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cicontract

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dsx-ai-factory/nvkr/internal/ownedcmd"
)

func TestChangelogLockedInstall(t *testing.T) {
	lockedNPMVersion(t, "tools/git-cliff", "git-cliff",
		"git-cliff-linux-x64", "git-cliff-linux-arm64", "git-cliff-darwin-x64", "git-cliff-darwin-arm64")
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	out, err := ownedcmd.CombinedOutput(ctx, "make", "-n", "-C", "../..", "changelog")
	if err != nil || !strings.Contains(string(out), "npm ci --prefix tools/git-cliff --include=optional --ignore-scripts") {
		t.Fatalf("make -n changelog: %v\n%s", err, out)
	}
}

// Exercise the real recipe and Git tag peeling without downloading npm packages.
func TestChangelogRefresh(t *testing.T) {
	makefile, err := filepath.Abs("../../Makefile")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_AUTHOR_NAME", "Test")
	t.Setenv("GIT_AUTHOR_EMAIL", "test@example.invalid")
	t.Setenv("GIT_COMMITTER_NAME", "Test")
	t.Setenv("GIT_COMMITTER_EMAIL", "test@example.invalid")
	const (
		previous = "## [v1.0.0](old)\n"
		current  = "## [v1.0.0](new)\n"
	)
	for _, tc := range []struct {
		name, requested, render, want, failure string
		shallow, noTags, shared                bool
		newTag                                 string
		hotfixes                               []string
	}{
		{name: "refresh", render: current, want: current},
		{name: "shallow", shallow: true, failure: "requires full Git history"},
		{name: "no matching tags", noTags: true, failure: "no source releases found"},
		{name: "dropped published heading", noTags: true, newTag: "v2.0.0", render: "## [v2.0.0]\n", failure: "missing release v1.0.0"},
		{name: "missing requested tag", requested: "v2.0.0", render: current, failure: "missing release v2.0.0"},
		{name: "unlisted tag omitted", newTag: "v1.1.0-rc.1", render: current, failure: "missing release v1.1.0-rc.1"},
		{name: "empty render", failure: "missing release v1.0.0"},
		{name: "shared commit", shared: true, render: current, failure: "v1.0.0 and v1.0.0-rc.1 share commit"},
		// Appended sections follow version order, not lexical order.
		{name: "hotfixes outside main", hotfixes: []string{"v1.0.10", "v1.0.2"}, requested: "v1.0.10", render: current,
			want: current + "\n## [v1.0.2](fix)\n\n- Fix\n\n## [v1.0.10](fix)\n\n- Fix\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			git := func(args ...string) { runIn(t, dir, "git", args...) }
			git("init", "-q", "-b", "main")
			// Column output and version-sort config must not change the tag inventory.
			git("config", "column.tag", "always")
			git("config", "versionsort.suffix", "-rc")
			git("commit", "--allow-empty", "-m", "feat: initial release")
			git("tag", "v1.0.0-alpha.1") // Not a release.
			if !tc.noTags {
				git("tag", "v1.0.0")
			}
			switch {
			case tc.shallow:
				runIn(t, dir, "sh", "-c", "git rev-parse HEAD > .git/shallow")
			case tc.shared:
				git("tag", "-a", "v1.0.0-rc.1", "-m", "candidate")
			case tc.newTag != "":
				git("commit", "--allow-empty", "-m", "feat: new release")
				git("tag", "-a", tc.newTag, "-m", "release")
			case len(tc.hotfixes) > 0:
				git("switch", "-c", "maintenance")
				for _, tag := range tc.hotfixes {
					git("commit", "--allow-empty", "-m", "fix: hotfix "+tag)
					git("tag", "-a", tag, "-m", "hotfix")
				}
				git("switch", "main")
			}

			const stub = `#!/bin/sh
set -eu
test "$1 $2 $3 $4 $5" = "--offline --no-exec --config cliff.toml --output"
if [ "$#" -eq 7 ]; then
    tag=$(git for-each-ref --points-at "$7" --format='%(refname:strip=2)' refs/tags)
    test -n "$tag"
    expected=$(git rev-parse "refs/tags/$tag^{commit}")
    test "$7" = "$expected" || { printf 'hotfix revision %s != peeled commit %s\n' "$7" "$expected" >&2; exit 1; }
    printf '## [%s](fix)\n\n- Fix\n\n%s\n' "$tag" "$RENDER" > "$6"
else
    printf '%s' "$RENDER" > "$6"
fi
`
			for name, data := range map[string]string{
				"bin/npm": "#!/bin/sh\nexit 0\n",
				"tools/git-cliff/node_modules/.bin/git-cliff": stub,
				"scripts/generate-changelog.sh":               string(readFile(t, "../../scripts/generate-changelog.sh")),
				"cliff.toml":                                  string(readFile(t, "../../cliff.toml")),
				"CHANGELOG.md":                                previous,
			} {
				path := filepath.Join(dir, name)
				if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(data), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			t.Setenv("PATH", filepath.Join(dir, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"))
			t.Setenv("RELEASE_TAG", tc.requested)
			t.Setenv("RENDER", tc.render)
			output, err := makeTarget(t, makefile, dir, "changelog")
			if (err != nil) != (tc.failure != "") || !strings.Contains(output, tc.failure) {
				t.Fatalf("make changelog: %v\n%s\nwant %q", err, output, tc.failure)
			}
			want := tc.want
			if tc.failure != "" {
				want = previous
			}
			if got := string(readFile(t, filepath.Join(dir, "CHANGELOG.md"))); got != want {
				t.Fatalf("changelog = %q, want %q", got, want)
			}
			// Scratch state lives below the ignored .nvkr/ and is removed on exit.
			if scratch, err := os.ReadDir(filepath.Join(dir, ".nvkr")); err != nil && !os.IsNotExist(err) || len(scratch) != 0 {
				t.Fatalf("changelog scratch left behind: %v %v", scratch, err)
			}
		})
	}
}
