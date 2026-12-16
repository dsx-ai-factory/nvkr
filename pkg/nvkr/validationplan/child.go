// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package validationplan

import (
	"bytes"
	"context"
	"encoding/json"
	stderrors "errors"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/dsx-ai-factory/nvkr/internal/ownedcmd"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/prealloc"
)

const (
	// DefaultChildTimeout bounds one planner run in a child process.
	DefaultChildTimeout = 15 * time.Minute

	childRequestLimit  = 16 << 20
	childResponseLimit = 32 << 20
	childStderrLimit   = 4 << 10
	childGrace         = 5 * time.Second
)

// Child runs a built-in planner in a child process. A planner can call code
// that takes no context and starts its own processes, so the parent cannot stop
// it in process. A child it started is stopped, with every process it started,
// when the context ends or Timeout passes. The group is sent SIGTERM when the
// stop begins. The call then waits up to the termination grace for the child to
// exit and its output pipes to close, sends SIGTERM again, waits the grace and
// sends SIGKILL, and waits the grace once more for the group to be gone. A
// process that outlasts that wait, such as one that stays a zombie because
// nothing reaps it, is not reported.
type Child struct {
	// Name is the built-in planner the child runs.
	Name string

	// Command is the child's executable and leading arguments. It reads one
	// request on its standard input, answers on its standard output, and calls
	// ServeChild.
	Command []string

	// Timeout bounds the run. Zero means DefaultChildTimeout.
	Timeout time.Duration

	// Env is the environment the child starts with. Nil means ChildEnvironment of
	// this process's environment, so a child never receives more than a planner
	// needs, and never a credential that planning does not use. TMPDIR is always
	// the scratch directory made for the call, whatever Env says.
	Env []string

	// Local answers Admit, which needs no release and no process.
	Local Planner
}

// withTempDir returns environ with TMPDIR set to dir.
func withTempDir(environ []string, dir string) []string {
	out := make([]string, 0, prealloc.Hint(len(environ), 1))
	for _, field := range environ {
		if !strings.HasPrefix(field, "TMPDIR=") {
			out = append(out, field)
		}
	}
	return append(out, "TMPDIR="+dir)
}

func (c Child) environment() []string {
	if c.Env != nil {
		return c.Env
	}
	return ChildEnvironment(os.Environ())
}

// childEnvironmentNames are the variables a planner's child process is given. They
// are the ones that Git, the executables it starts and source import consult to
// find programs, configuration, credentials and certificates, and nothing else.
var childEnvironmentNames = map[string]bool{
	"PATH": true, "HOME": true, "XDG_CONFIG_HOME": true, "TMPDIR": true, "LANG": true,
	"SSH_AUTH_SOCK": true,
	"HTTPS_PROXY":   true, "https_proxy": true, "HTTP_PROXY": true, "http_proxy": true,
	"NO_PROXY": true, "no_proxy": true, "ALL_PROXY": true, "all_proxy": true,
	"GIT_SSL_CAINFO": true, "SSL_CERT_FILE": true, "SSL_CERT_DIR": true,
	"GIT_CONFIG_COUNT": true,
}

// ChildEnvironment keeps the variables of environ that a planner's child process
// needs. A registry password, a CI storage token or a Git variable that points
// at another repository is not among them. The GIT_CONFIG_* redirects are kept
// because source import admits an insteadOf redirect and refuses any other
// entry, and it is the child that checks them.
func ChildEnvironment(environ []string) []string {
	var kept []string
	for _, field := range environ {
		name, _, _ := strings.Cut(field, "=")
		if childEnvironmentNames[name] || strings.HasPrefix(name, "LC_") ||
			strings.HasPrefix(name, "GIT_CONFIG_KEY_") || strings.HasPrefix(name, "GIT_CONFIG_VALUE_") {
			kept = append(kept, field)
		}
	}
	return kept
}

// DetachGitEnvironment removes every GIT_* variable from this process and
// returns the environment as it was. Git reads GIT_DIR, GIT_OBJECT_DIRECTORY,
// GIT_REPLACE_REF_BASE, GIT_CONFIG_PARAMETERS and similar settings ahead of the
// directory a command runs in, so a Git command that code in this process
// starts would otherwise read another repository than the one it was pointed
// at. The returned list is for the code that passes Git its settings explicitly.
func DetachGitEnvironment() []string {
	environ := os.Environ()
	for _, field := range environ {
		name, _, _ := strings.Cut(field, "=")
		if strings.HasPrefix(name, "GIT_") {
			_ = os.Unsetenv(name)
		}
	}
	return environ
}

// Admit checks the planner's own files and run-scoped values in this process,
// before any child exists, through the planner it stands for.
func (c Child) Admit(root, config string, vars map[string]string) error {
	if a, ok := c.Local.(Admitter); ok {
		return a.Admit(root, config, vars)
	}
	return nil
}

type childRequest struct {
	Planner string
	Input   Input
}

type childResponse struct {
	Result *Result
	Code   e.Code
	Error  string
}

// Plan runs the planner in a child process and returns what it returns.
func (c Child) Plan(ctx context.Context, in Input) (result Result, err error) {
	if ctx == nil {
		return Result{}, e.New(e.CodeUsage, "planning in a child process requires context")
	}
	if len(c.Command) == 0 || strings.TrimSpace(c.Command[0]) == "" || strings.TrimSpace(c.Name) == "" {
		return Result{}, e.New(e.CodeUsage, "planning in a child process requires a planner and a command")
	}
	if err := ctx.Err(); err != nil {
		return Result{}, e.Wrap(e.CodeTimeout, err, "planner %q canceled", c.Name)
	}
	request, err := encodeJSON(childRequest{Planner: c.Name, Input: in})
	if err != nil {
		return Result{}, e.Wrap(e.CodeInternal, err, "encoding the request for planner %q", c.Name)
	}
	if len(request) > childRequestLimit {
		return Result{}, e.New(e.CodeUsage, "the request for planner %q exceeds %d bytes", c.Name, childRequestLimit)
	}

	timeout := c.Timeout
	if timeout <= 0 {
		timeout = DefaultChildTimeout
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	// The child's temporary directory is made here and removed when the call ends,
	// because a child that is stopped cannot remove what it wrote, and a planner
	// that fetches a source tree writes a large one.
	scratch, err := os.MkdirTemp("", "nvkr-planner-")
	if err != nil {
		return Result{}, e.Wrap(e.CodeInternal, err, "creating the scratch directory for planner %q", c.Name)
	}
	defer func() {
		if removeErr := os.RemoveAll(scratch); removeErr != nil {
			result = Result{}
			err = stderrors.Join(err, e.Wrap(e.CodeInternal, removeErr, "removing the scratch directory of planner %q", c.Name))
		}
	}()

	cmd := exec.CommandContext(runCtx, c.Command[0], c.Command[1:]...)
	cmd.Env = withTempDir(c.environment(), scratch)
	// A Git command that code in the child starts without a directory of its own
	// then runs in the scratch directory and not in a repository of the caller's.
	// Paths in the request are therefore absolute, as the snapshot's are.
	cmd.Dir = scratch
	if err := ownedcmd.ConfigureCancellation(cmd, childGrace); err != nil {
		return Result{}, e.Wrap(e.CodeEngineCapability, err, "planner %q cannot run in an owned child process on this host", c.Name)
	}
	var stdout limitedBuffer
	stdout.limit = childResponseLimit
	var stderr limitedBuffer
	stderr.limit = childStderrLimit
	cmd.Stdin = bytes.NewReader(request)
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	runErr := ownedcmd.Run(runCtx, cmd)

	// A stop is reported as one whatever the child printed, so a result it
	// managed to write before it was stopped is never used.
	if err := ctx.Err(); err != nil {
		return Result{}, e.Wrap(e.CodeTimeout, err, "planner %q canceled", c.Name)
	}
	if stderrors.Is(runCtx.Err(), context.DeadlineExceeded) {
		return Result{}, e.New(e.CodeTimeout, "planner %q did not finish within %s", c.Name, timeout)
	}
	if stdout.exceeded {
		return Result{}, e.New(e.CodeInternal, "planner %q wrote more than %d bytes", c.Name, childResponseLimit)
	}
	var response childResponse
	decoded := decodeChildResponse(stdout.Bytes(), &response)
	if decoded == nil && response.Error != "" {
		return Result{}, e.New(codeOrInternal(response.Code), "%s", response.Error)
	}
	if runErr != nil {
		return Result{}, e.Wrap(e.CodeInternal, runErr, "planner %q failed: %s", c.Name, strings.TrimSpace(stderr.String()))
	}
	if decoded != nil {
		return Result{}, e.Wrap(e.CodeInternal, decoded, "planner %q wrote no usable result", c.Name)
	}
	if response.Result == nil {
		return Result{}, e.New(e.CodeInternal, "planner %q wrote no result", c.Name)
	}
	return *response.Result, nil
}

// ServeChild reads one request, runs the planner it names and writes the
// answer. A planner's failure is an answer and keeps its code, so only a
// failure to read or write is returned.
func ServeChild(ctx context.Context, r io.Reader, w io.Writer, planners map[string]Planner) error {
	raw, err := io.ReadAll(io.LimitReader(r, childRequestLimit+1))
	if err != nil {
		return e.Wrap(e.CodeUsage, err, "reading the planner request")
	}
	if len(raw) > childRequestLimit {
		return e.New(e.CodeUsage, "the planner request exceeds %d bytes", childRequestLimit)
	}
	var request childRequest
	if err := validateChildDocument(raw, &request); err != nil {
		return e.Wrap(e.CodeUsage, err, "the planner request is not a strict JSON document")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil {
		return e.Wrap(e.CodeUsage, err, "decoding the planner request")
	}
	if err := noMoreDocuments(decoder); err != nil {
		return e.Wrap(e.CodeUsage, err, "the planner request holds more than one document")
	}
	planner, ok := planners[request.Planner]
	var response childResponse
	switch {
	case !ok:
		response = childResponse{Code: e.CodeUnsupported, Error: "planner " + request.Planner + " is not built in"}
	default:
		result, planErr := planner.Plan(ctx, request.Input)
		if planErr != nil {
			var coded *e.Error
			code := e.CodeInternal
			message := strings.TrimSpace(planErr.Error())
			if stderrors.As(planErr, &coded) {
				code = coded.Code
				// The parent adds the code back, so the message travels without it.
				message = strings.TrimSpace(strings.TrimPrefix(message, "["+string(code)+"]"))
			}
			response = childResponse{Code: code, Error: message}
		} else {
			response = childResponse{Result: &result}
		}
	}
	out, err := encodeJSON(response)
	if err != nil {
		return e.Wrap(e.CodeInternal, err, "encoding the planner answer")
	}
	if _, err := w.Write(out); err != nil {
		return e.Wrap(e.CodeInternal, err, "writing the planner answer")
	}
	return nil
}

// codeOrInternal keeps a code the child reported and maps anything this build
// does not know to an internal error, so a child cannot invent one.
func codeOrInternal(code e.Code) e.Code {
	if code == "" {
		return e.CodeInternal
	}
	for _, known := range e.AllCodes {
		if known == code {
			return code
		}
	}
	return e.CodeInternal
}

// validateChildDocument refuses a repeated member anywhere in the document and
// a member that encoding/json would bind to a field of out only through its
// case-insensitive match. Names inside a map keep their case, so a result may
// hold capability keys that differ only by case.
func validateChildDocument(raw []byte, out any) error {
	if err := canonical.ValidateJSONDocument(raw); err != nil {
		return err
	}
	return canonical.RejectFieldAliases(raw, out)
}

func decodeChildResponse(raw []byte, into *childResponse) error {
	if err := validateChildDocument(raw, into); err != nil {
		return err
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(into); err != nil {
		return err
	}
	return noMoreDocuments(decoder)
}

// noMoreDocuments fails unless the decoder is at the end of its input. Unlike
// Decoder.More, it also refuses a stray closing bracket or brace after the
// document.
func noMoreDocuments(decoder *json.Decoder) error {
	var extra json.RawMessage
	if err := decoder.Decode(&extra); !stderrors.Is(err, io.EOF) {
		return stderrors.New("trailing data after the document")
	}
	return nil
}

// encodeJSON encodes v without escaping the characters HTML would, so a value
// that holds one reaches the other side as written.
func encodeJSON(v any) ([]byte, error) {
	var buf bytes.Buffer
	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(v); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// limitedBuffer keeps what fits in limit and records that more arrived. It never
// fails a write, so a child that writes too much is not blocked on a full pipe
// while it is being stopped. It holds its buffer by name, so io.Copy cannot
// reach the buffer's ReadFrom and bypass the limit.
type limitedBuffer struct {
	buf      bytes.Buffer
	limit    int
	exceeded bool
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	room := b.limit - b.buf.Len()
	if room < len(p) {
		b.exceeded = true
		if room > 0 {
			b.buf.Write(p[:room])
		}
		return len(p), nil
	}
	return b.buf.Write(p)
}

func (b *limitedBuffer) Bytes() []byte  { return b.buf.Bytes() }
func (b *limitedBuffer) String() string { return b.buf.String() }
