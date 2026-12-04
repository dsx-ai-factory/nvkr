// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package pipeline

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/dsx-ai-factory/nvkr/internal/securepath"
	"github.com/dsx-ai-factory/nvkr/internal/sourcegit"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
)

// sourceSubmodules uses the normal Git owner even for a descriptor-held root.
// Sources with neither a descriptor nor recorded omissions retain their existing
// admission path without new Git queries. Receipt paths are descriptive, never
// proof of omission.
func sourceSubmodules(ctx context.Context, root string, expected ...[]string) ([]string, error) {
	if len(expected) > 0 && !sourcegit.ValidSubmodulePaths(expected[0]) {
		return nil, e.New(e.CodeEngineCapability, "source receipt has invalid ignored submodule paths")
	}
	info, err := os.Lstat(filepath.Join(root, ".git"))
	if (err != nil && !os.IsNotExist(err)) || (err == nil && !info.IsDir()) {
		return nil, e.New(e.CodeEngineCapability, "source submodule inspection requires plain Git metadata")
	}
	if _, descriptorErr := os.Lstat(filepath.Join(root, ".gitmodules")); os.IsNotExist(descriptorErr) {
		if len(expected) == 0 || len(expected[0]) == 0 {
			return nil, nil
		}
		return nil, e.New(e.CodeEngineCapability, "source receipt records ignored submodules without a .gitmodules descriptor")
	}
	if err != nil {
		return nil, e.New(e.CodeEngineCapability, "source submodule inspection requires plain Git metadata")
	}
	opts := RunOptions{Ctx: ctx}
	if runtime.GOOS == "linux" {
		directory, _, err := securepath.OpenDirectory(root)
		if err != nil {
			return nil, e.Wrap(e.CodeEngineCapability, err, "holding source submodule root")
		}
		defer directory.Close()
		git, _, err := securepath.OpenChild(directory, ".git", true)
		if err != nil {
			return nil, e.Wrap(e.CodeEngineCapability, err, "holding source submodule metadata")
		}
		defer git.Close()
		opts.fetchDirectory, opts.fetchGitDirectory = directory, git
	} else {
		root, err = filepath.Abs(root)
		if err != nil {
			return nil, err
		}
	}
	raw, err := sourceFetchGitOut(opts, root, "ls-files", "--cached", "--format=%(objectmode)%x09%(path)", "-z")
	if err != nil {
		return nil, err
	}
	paths, err := sourcegit.IndexGitlinks([]byte(raw))
	if err != nil {
		return nil, err
	}
	if len(expected) > 0 && !slices.Equal(paths, expected[0]) {
		return nil, e.New(e.CodeEngineCapability, "source receipt ignored submodules differ from its pinned checkout")
	}
	return paths, nil
}

// Ordinary transported closures omit Git metadata. At the build boundary only,
// permit an empty regular descriptor with no recorded omissions; materialization
// still authenticates the complete closure against its fetch receipt. Checkout
// admission and sources recording any omissions continue to require Git.
func sourceBuildSubmodules(ctx context.Context, root string, expected []string) ([]string, error) {
	if _, err := os.Lstat(filepath.Join(root, ".git")); os.IsNotExist(err) && len(expected) == 0 {
		raw, readErr := readRegularBeneathContext(ctx, root, ".gitmodules", 0)
		if ctx.Err() != nil {
			return nil, e.Wrap(e.CodeTimeout, ctx.Err(), "source submodule descriptor inspection canceled")
		}
		if readErr == nil && len(raw) == 0 {
			return nil, nil
		}
	}
	return sourceSubmodules(ctx, root, expected)
}

// sourceClosureSubmodules permits metadata-free private closures only at hash
// and copy boundaries. Checkout callers must first authenticate via sourceSubmodules.
func sourceClosureSubmodules(ctx context.Context, root string, verified ...[]string) ([]string, error) {
	if _, err := os.Lstat(filepath.Join(root, ".git")); os.IsNotExist(err) {
		if len(verified) == 0 {
			return nil, nil
		}
		if !sourcegit.ValidSubmodulePaths(verified[0]) {
			return nil, e.New(e.CodeEngineCapability, "source snapshot has invalid ignored submodule paths")
		}
		return verified[0], nil
	}
	return sourceSubmodules(ctx, root, verified...)
}

// admitSubmoduleBuild is the build-input boundary. Generic commands cannot prove
// dependency non-use by static analysis. Only an offline OCI producer consuming
// the private snapshot with every gitlink omitted gets the absence guarantee.
// Text mentions are conservative refusals, not an interpreter for shell syntax.
func admitSubmoduleBuild(n ir.Node, paths []string) error {
	if len(paths) == 0 {
		return nil
	}
	inputs := []string{sourceRelativeDeclaration(n.Workdir), sourceRelativeDeclaration(n.WriteDir), sourceRelativeDeclaration(n.ArtifactPath)}
	if err := sourcegit.RefuseSubmoduleInputs(paths, inputs); err != nil {
		return err
	}
	declarations := append(slices.Clone(n.Command), n.Workdir, n.WriteDir, n.ArtifactPath)
	for _, env := range n.Env {
		declarations = append(declarations, env.Value)
	}
	for _, patch := range n.Patches {
		declarations = append(declarations, patch.Content)
	}
	for i := range declarations {
		declarations[i] = sourceRelativeDeclaration(declarations[i])
	}
	if err := refuseSubmoduleMentions(paths, declarations); err != nil {
		return err
	}
	workdir := sourceRelativeDeclaration(n.Workdir)
	if workdir == "" {
		workdir = "."
	}
	for _, input := range append(slices.Clone(n.Command), n.WriteDir, n.ArtifactPath) {
		if filepath.IsAbs(input) {
			input = sourceRelativeDeclaration(input)
		} else {
			input = filepath.Join(workdir, input)
		}
		if err := sourcegit.RefuseSubmoduleInputs(paths, []string{input}); err != nil {
			return err
		}
	}
	for _, path := range paths {
		if relative, err := filepath.Rel(workdir, path); err == nil {
			if err := refuseSubmoduleMentions([]string{relative}, declarations); err != nil {
				return e.New(e.CodeEngineCapability, "selected build input needs submodule %s, which is not fetched", path)
			}
		}
	}
	if n.BuilderType != ir.BuilderOCIHermetic || n.Network != ir.NetworkNone || !n.SourceReadOnly || n.WriteDir == "" || len(n.Materials) != 0 || n.Packer != nil || n.Disk != nil {
		return e.New(e.CodeEngineCapability, "cannot bound selected build inputs outside submodule %s", paths[0])
	}
	return nil
}

// Git owns patch syntax, quoted paths, renames and strip rules. Only its
// documented --numstat -z records are inspected here. Refuse unknown framing.
func admitSubmodulePatches(ctx context.Context, n ir.Node, root string, paths []string) error {
	if len(paths) == 0 {
		return nil
	}
	for _, patch := range n.Patches {
		// Forward numstat reports the destination; reverse reports the source.
		// Let Git decode both, including octal-quoted rename endpoints.
		for _, reverse := range []bool{false, true} {
			args := []string{"apply", "--no-index", "--numstat", "-z"}
			if reverse {
				args = append(args, "--reverse")
			}
			args = append(args, "-")
			bounded, cancel := context.WithTimeout(ctx, 30*time.Second)
			command, err := sourcegit.LocalCommand(bounded, os.Environ(), "", args...)
			if err != nil {
				cancel()
				return err
			}
			configureCommandCancellation(command, 10*time.Second)
			command.Dir = root
			command.Stdin = strings.NewReader(patch.Content)
			command.Env = append(command.Env, "GIT_CEILING_DIRECTORIES="+filepath.Dir(root))
			var stdout, stderr containerPlatformBuffer
			command.Stdout, command.Stderr = &stdout, &stderr
			err = runOwnedCommand(bounded, command)
			canceled := bounded.Err()
			cancel()
			if canceled != nil {
				return e.Wrap(e.CodeTimeout, canceled, "submodule patch inspection canceled")
			}
			if err != nil || stdout.overflow || stderr.overflow || stderr.buffer.Len() != 0 {
				return e.New(e.CodeEngineCapability, "cannot bound patch inputs outside submodule %s", paths[0])
			}
			raw := stdout.buffer.Bytes()
			for len(raw) > 0 {
				record, rest, terminated := bytes.Cut(raw, []byte{0})
				_, record, first := bytes.Cut(record, []byte{'\t'})
				_, path, second := bytes.Cut(record, []byte{'\t'})
				if !terminated || !first || !second || len(path) == 0 {
					return e.New(e.CodeEngineCapability, "cannot bound patch inputs outside submodule %s", paths[0])
				}
				if err := sourcegit.RefuseSubmoduleInputs(paths, []string{string(path)}); err != nil {
					return err
				}
				raw = rest
			}
		}
	}
	return nil
}

// Map source mount references to checkout-relative declarations before literal
// scanning. Boundaries preserve component names such as /src-other and /other/src.
// This remains a conservative text scan, not shell or patch syntax interpretation.
func sourceRelativeDeclaration(declaration string) string {
	var mapped strings.Builder
	for offset := 0; ; {
		at := strings.Index(declaration[offset:], "/src")
		if at < 0 {
			mapped.WriteString(declaration[offset:])
			return mapped.String()
		}
		at += offset
		before, _ := utf8.DecodeLastRuneInString(declaration[:at])
		after, _ := utf8.DecodeRuneInString(declaration[at+len("/src"):])
		mapped.WriteString(declaration[offset:at])
		if before != '/' && !submoduleReferenceComponent(before) && !submoduleReferenceComponent(after) {
			mapped.WriteByte('.')
		} else {
			mapped.WriteString("/src")
		}
		offset = at + len("/src")
	}
}

// Outputs are checked against the same recorded symlinks as source members,
// before mountpoint creation and again for each consumer of a cached snapshot.
func admitSubmoduleOutputs(ctx context.Context, n ir.Node, paths []string, symlinks map[string]string) error {
	inputs := []string{sourceRelativeDeclaration(n.WriteDir), sourceRelativeDeclaration(n.ArtifactPath)}
	workdir := sourceRelativeDeclaration(n.Workdir)
	for _, output := range []string{n.WriteDir, n.ArtifactPath} {
		if !filepath.IsAbs(output) && workdir != "" && workdir != "." {
			// Preserve components until symlinks have been substituted.
			inputs = append(inputs, workdir+"/"+output)
		}
	}
	return refuseSubmoduleResolvedInputs(ctx, paths, symlinks, inputs)
}

func refuseSubmoduleMentions(paths, declarations []string) error {
	for _, path := range paths {
		for _, declaration := range declarations {
			for rest := declaration; ; {
				at := strings.Index(rest, path)
				if at < 0 {
					break
				}
				before, _ := utf8.DecodeLastRuneInString(rest[:at])
				after, _ := utf8.DecodeRuneInString(rest[at+len(path):])
				if !submoduleReferenceComponent(before) && !submoduleReferenceComponent(after) {
					return e.New(e.CodeEngineCapability, "selected build input needs submodule %s, which is not fetched", path)
				}
				rest = rest[at+len(path):]
			}
		}
	}
	return nil
}

// Slash separates components; punctuation used within a component does not.
// This detects literal mentions only, without parsing producer languages.
func submoduleReferenceComponent(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsNumber(r) || strings.ContainsRune("_.-", r)
}

func warnIgnoredSubmodules(output io.Writer, n ir.Node, paths []string) {
	if output != nil && len(paths) != 0 {
		fmt.Fprintf(output, "source %s@%s has submodules %s that this build does not use; they are not fetched\n", n.SourceDest, n.SourceCommit, strings.Join(paths, ","))
	}
}

// sourceVisibleNames omits gitlink directories and ancestors containing only
// omitted directories. Absent and empty gitlink paths therefore produce identical
// snapshots. It never enumerates the contents of a gitlink.
func sourceVisibleNames(ctx context.Context, directory *os.File, prefix string, paths []string) ([]string, error) {
	names, err := sourceChildNames(directory)
	if err != nil || len(paths) == 0 {
		return names, err
	}
	visible := make([]string, 0, len(names))
	for _, name := range names {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		relative := filepath.ToSlash(filepath.Join(prefix, name))
		if slices.Contains(paths, relative) {
			continue
		}
		ancestor := false
		for _, path := range paths {
			ancestor = ancestor || strings.HasPrefix(path, relative+"/")
		}
		if ancestor {
			child, _, err := securepath.OpenChild(directory, name, true)
			if err != nil {
				return nil, e.New(e.CodeEngineCapability, "source submodule ancestor has an unsupported type")
			}
			children, readErr := sourceVisibleNames(ctx, child, relative, paths)
			closeErr := child.Close()
			if readErr != nil {
				return nil, readErr
			}
			if closeErr != nil {
				return nil, closeErr
			}
			if len(children) == 0 {
				continue
			}
		}
		visible = append(visible, name)
	}
	return visible, nil
}

// Check the symlink targets actually inspected by the closure walker, including
// aliases of directories. filepath.EvalSymlinks cannot resolve omitted (missing)
// gitlinks, so this checks only component substitution in that bounded record;
// it never follows a filesystem path or interprets a producer language.
func refuseSubmoduleSymlinks(ctx context.Context, paths []string, symlinks map[string]string) error {
	if len(paths) == 0 {
		return nil
	}
	names := make([]string, 0, len(symlinks))
	for name := range symlinks {
		names = append(names, name)
	}
	slices.Sort(names)
	return refuseSubmoduleResolvedInputs(ctx, paths, symlinks, names)
}

// Resolve only the symlinks recorded by the closure walker. Unlike filesystem
// resolution, this also checks missing gitlinks and not-yet-created output paths.
func refuseSubmoduleResolvedInputs(ctx context.Context, paths []string, symlinks map[string]string, inputs []string) error {
	if len(paths) == 0 {
		return nil
	}
	for _, input := range inputs {
		if filepath.IsAbs(input) {
			return e.New(e.CodeEngineCapability, "source submodule path escapes the closure")
		}
		pending := strings.Split(filepath.ToSlash(input), "/")
		var resolved []string
		seen := make(map[string]bool)
		links := 0
		for len(pending) > 0 {
			if err := ctx.Err(); err != nil {
				return e.Wrap(e.CodeTimeout, err, "source submodule symlink inspection canceled")
			}
			part := pending[0]
			pending = pending[1:]
			switch part {
			case "", ".":
				continue
			case "..":
				if len(resolved) == 0 {
					return e.New(e.CodeEngineCapability, "source submodule symlink escapes the closure")
				}
				resolved = resolved[:len(resolved)-1]
				continue
			}
			candidate := strings.Join(append(slices.Clone(resolved), part), "/")
			if err := sourcegit.RefuseSubmoduleInputs(paths, []string{candidate}); err != nil {
				return err
			}
			if target, ok := symlinks[candidate]; ok {
				if filepath.IsAbs(target) {
					return e.New(e.CodeEngineCapability, "source submodule symlink escapes the closure")
				}
				state := candidate + "\x00" + strings.Join(pending, "/")
				links++
				if seen[state] || links > 40 || len(target)+len(strings.Join(pending, "/")) > 1<<20 {
					return e.New(e.CodeEngineCapability, "source submodule symlink resolution exceeds its bound or cycles")
				}
				seen[state] = true
				pending = append(strings.Split(target, "/"), pending...)
			} else {
				resolved = append(resolved, part)
			}
		}
	}
	return nil
}

// A metadata-free snapshot may contain no gitlink member, including an empty
// directory. Checkout emptiness is checked separately by the Git owner.
func checkSnapshotSubmoduleAbsence(root string, paths []string) error {
	if len(paths) == 0 {
		return nil
	}
	if _, err := os.Lstat(filepath.Join(root, ".git")); err == nil {
		return nil
	}
	for _, path := range paths {
		if _, err := os.Lstat(filepath.Join(root, filepath.FromSlash(path))); !os.IsNotExist(err) {
			return e.New(e.CodeEngineCapability, "source closure member needs submodule %s, which is not fetched", path)
		}
	}
	return nil
}
