// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

// The s3-get node image check: the same bytes, digest, length and qcow2 checks as http-get, with the bytes read
// through the S3 API under the role the job assumed instead of over the CDN.
//
// The CDN that serves node images sits behind an address allowlist that a GitHub-hosted runner is not on, so an
// http-get from the runner is refused before any object is looked up. The bucket policy grants the role its own
// read access with no address condition, so a job that assumed the role can read the object itself. What this
// establishes is what http-get establishes about the bytes: this run read the object the URL names and it hashes
// to the digest the lane names. It does not show that the hardware site can fetch the image through the CDN.
//
// The fetch is the AWS CLI, run as a child process this file owns. Every command is bound by a context, the
// stream is stopped and joined when the body is closed, a stalled stream is killed after the inactivity limit,
// and what the CLI prints on failure is redacted before it reaches a log: the run logs are public, and the CLI
// can name the bucket, a role or an account.

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// cliWaitDelay is how long a stopped command may keep its output pipes open before they are closed on it. A
	// child of the CLI that inherited them would otherwise hold the stop for as long as the child lives.
	cliWaitDelay = 2 * time.Second
	// maxCLIText bounds what is kept of a failed command's output.
	maxCLIText = 4096
	// maxCLIMessage bounds what a message repeats of it.
	maxCLIMessage = 300
)

var (
	// S3 bucket names: 3 to 63 lower-case letters, digits, dots and hyphens, starting and ending with an
	// alphanumeric.
	bucketPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$`)
	// The object key of a content-addressed blob. The CDN has no origin path, so the URL's path is the key. A
	// percent escape is refused, so the key is the same text whether the path is read escaped or decoded.
	s3KeyPattern = regexp.MustCompile(`^[A-Za-z0-9._~+=/-]+/blobs/sha256/[0-9a-f]{64}$`)

	arnPattern     = regexp.MustCompile(`arn:[A-Za-z0-9-]+:[^\s"',]*`)
	accountPattern = regexp.MustCompile(`\b[0-9]{12}\b`)
)

// s3FetcherFor builds the fetcher for a bucket. A test replaces it.
var s3FetcherFor = func(bucket string) fetcher { return awsS3Fetcher{bucket: bucket} }

// s3KeyOf returns the object key the node image URL names, or refuses a URL that does not name a plain key.
func s3KeyOf(rawURL string) (string, error) {
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Scheme != "https" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", unsupported("%s", imageURLMessage)
	}
	key := strings.TrimPrefix(parsed.EscapedPath(), "/")
	if !s3KeyPattern.MatchString(key) {
		return "", unsupported("the node image URL's path is not a plain object key ending in blobs/sha256/HEX")
	}
	return key, nil
}

// awsS3Fetcher reads one object through the AWS CLI, as the fetcher interface's one open call. It answers 200 with
// the object's length and a body that is the CLI's output, or fails; it never answers an HTTP error status.
type awsS3Fetcher struct {
	bucket string
	// aws is the CLI to run. Empty means aws on the PATH.
	aws string
}

func (f awsS3Fetcher) executable() string {
	if f.aws != "" {
		return f.aws
	}
	return "aws"
}

// awsEnvironment gives the CLI the credentials the job assumed and nothing else of the job's environment: the
// PATH to find the tools, a HOME, and the AWS_ variables the credentials step exported. It turns off the pager
// and instance metadata lookups, so a command can neither wait on a terminal nor look for another identity.
func awsEnvironment() []string {
	var env []string
	for _, item := range os.Environ() {
		name, _, _ := strings.Cut(item, "=")
		if name == "PATH" || name == "HOME" || name == "TMPDIR" || strings.HasPrefix(name, "AWS_") {
			env = append(env, item)
		}
	}
	// With duplicate names the last value is the one used.
	return append(env, "AWS_PAGER=", "AWS_EC2_METADATA_DISABLED=true")
}

// redactCLI makes what the CLI printed safe for a public log: it removes ARNs, the bucket and any 12-digit
// number, keeps one line and bounds its length.
func redactCLI(text, bucket string) string {
	text = arnPattern.ReplaceAllString(text, "<arn>")
	if bucket != "" {
		text = strings.ReplaceAll(text, bucket, "<bucket>")
	}
	text = accountPattern.ReplaceAllString(text, "<account>")
	text = strings.Join(strings.Fields(text), " ")
	if len(text) > maxCLIMessage {
		text = text[:maxCLIMessage] + "..."
	}
	return text
}

// cappedBuffer keeps the first maxCLIText bytes written to it and discards the rest.
type cappedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (c *cappedBuffer) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if room := maxCLIText - c.buf.Len(); room > 0 {
		c.buf.Write(p[:min(room, len(p))])
	}
	return len(p), nil
}

func (c *cappedBuffer) String() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.buf.String()
}

func cliSeconds(d time.Duration) string {
	return strconv.Itoa(max(1, int(d.Seconds())))
}

func (f awsS3Fetcher) open(ctx context.Context, rawURL string, _ http.Header, perRead time.Duration) (*imageResponse, error) {
	key, err := s3KeyOf(rawURL)
	if err != nil {
		return nil, err
	}
	length, err := f.contentLength(ctx, key, perRead)
	if err != nil {
		return nil, err
	}
	return f.start(ctx, key, perRead, length)
}

// contentLength asks the object store for the object's size, which also shows the object exists and the role may
// read it. It is the declared length the stream is held to.
func (f awsS3Fetcher) contentLength(ctx context.Context, key string, perRead time.Duration) (int64, error) {
	bound, cancel := context.WithTimeout(ctx, perRead)
	defer cancel()
	seconds := cliSeconds(perRead)
	cmd := exec.CommandContext(bound, f.executable(), "s3api", "head-object",
		"--bucket", f.bucket, "--key", key, "--query", "ContentLength", "--output", "text",
		"--no-cli-pager", "--cli-read-timeout", seconds, "--cli-connect-timeout", seconds)
	cmd.Env = awsEnvironment()
	cmd.WaitDelay = cliWaitDelay
	var out, stderr cappedBuffer
	cmd.Stdout, cmd.Stderr = &out, &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return 0, ctx.Err()
		}
		return 0, fmt.Errorf("the object store did not answer a size request: %v: %s", err, redactCLI(stderr.String(), f.bucket))
	}
	text := strings.TrimSpace(out.String())
	size, parseErr := strconv.ParseInt(text, 10, 64)
	if parseErr != nil || !asciiDigits(text) {
		return 0, fmt.Errorf("the object store answered a size request with %q, not a byte count", redactCLI(text, f.bucket))
	}
	return size, nil
}

// start runs the CLI that writes the object to its standard output and returns the stream as a response body.
func (f awsS3Fetcher) start(ctx context.Context, key string, perRead time.Duration, length int64) (*imageResponse, error) {
	streamCtx, cancel := context.WithCancel(ctx)
	seconds := cliSeconds(perRead)
	cmd := exec.CommandContext(streamCtx, f.executable(), "s3", "cp", "s3://"+f.bucket+"/"+key, "-",
		"--only-show-errors", "--no-cli-pager", "--cli-read-timeout", seconds, "--cli-connect-timeout", seconds)
	cmd.Env = awsEnvironment()
	cmd.WaitDelay = cliWaitDelay
	stderr := &cappedBuffer{}
	cmd.Stderr = stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		cancel()
		return nil, fmt.Errorf("the object store client could not start: %v", err)
	}
	body := &processBody{stdout: stdout, cmd: cmd, cancel: cancel, stderr: stderr, bucket: f.bucket}
	return &imageResponse{
		status: http.StatusOK,
		reason: "OK",
		header: http.Header{"Content-Length": {strconv.FormatInt(length, 10)}},
		body:   body,
		limit:  body.limit,
	}, nil
}

// processBody is the output of a child process as a response body. Closing it stops the process and joins it.
type processBody struct {
	stdout io.ReadCloser
	cmd    *exec.Cmd
	cancel context.CancelFunc
	stderr *cappedBuffer
	bucket string

	// The wait runs once and outside mu, so a stall timer that needs mu can still stop a process that closed its
	// output and did not exit.
	once    sync.Once
	waitErr error

	mu       sync.Mutex
	timer    *time.Timer
	idle     time.Duration
	idled    bool
	finished bool
}

// limit bounds the next read: a stream that sends nothing for d is killed. Each call restarts the bound.
func (b *processBody) limit(d time.Duration) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.finished {
		return
	}
	if b.timer != nil {
		b.timer.Stop()
	}
	b.idle = d
	b.timer = time.AfterFunc(d, func() {
		b.mu.Lock()
		b.idled = true
		b.mu.Unlock()
		b.cancel()
		// A child of the CLI can hold the pipe open after the CLI is killed. Closing the read end releases the
		// read that is waiting on it.
		_ = b.stdout.Close()
	})
}

// finish joins the process once and returns the reason it did not succeed, or nil.
func (b *processBody) finish() error {
	b.mu.Lock()
	b.finished = true
	if b.timer != nil {
		b.timer.Stop()
	}
	b.mu.Unlock()
	b.once.Do(func() {
		b.waitErr = b.cmd.Wait()
		b.cancel()
	})
	if b.waitErr == nil {
		return nil
	}
	b.mu.Lock()
	idled, idle := b.idled, b.idle
	b.mu.Unlock()
	if idled {
		return fmt.Errorf("the object stream sent nothing for %gs and was stopped", idle.Seconds())
	}
	return fmt.Errorf("the object store client failed: %v: %s", b.waitErr, redactCLI(b.stderr.String(), b.bucket))
}

func (b *processBody) Read(p []byte) (int, error) {
	n, err := b.stdout.Read(p)
	if err == nil {
		return n, nil
	}
	// A process that was killed or failed closes its output like one that finished, and a stopped stream's pipe
	// is closed under the read. Its exit decides what happened.
	if failure := b.finish(); failure != nil {
		return n, failure
	}
	return n, err
}

// Close stops the process and joins it. It is safe after the stream ended and safe to call twice.
func (b *processBody) Close() error {
	b.cancel()
	_ = b.finish()
	return nil
}
