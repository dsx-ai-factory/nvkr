// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

// Contracts for the s3-get node image check.
//
// A stand-in program replaces the AWS CLI, so these run the real child-process handling: what the CLI is asked,
// what environment it sees, what happens when it fails or stalls, and what a public log may see of its output.
// They say nothing about a real bucket, a real role or the real CLI: only a run that assumes the role shows those.

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	nerrors "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

const (
	s3TestBucket = "test-bucket"
	s3TestRole   = "arn:aws:sts::123456789012:assumed-role/some-role/some-session"
)

var s3TestKey = "nvkr-packages/os-image/blobs/sha256/" + testDigest

// standInAWS writes a program that answers the two commands the check runs. head and cp are the shell bodies for
// head-object and cp. Every call records its arguments and the names (never the values) of its environment.
func standInAWS(t *testing.T, head, cp string) (executable, dir string) {
	t.Helper()
	dir = t.TempDir()
	object := filepath.Join(dir, "object.bin")
	if err := os.WriteFile(object, testImage, 0o600); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\n" +
		"printf '%s\\n' \"$@\" > \"" + dir + "/args-$2.log\"\n" +
		"env | sed 's/=.*//' | sort > \"" + dir + "/env-$2.log\"\n" +
		"OBJECT=\"" + object + "\"\n" +
		"case \"$2\" in\n" +
		"head-object)\n" + head + "\n;;\n" +
		"cp)\n" + cp + "\n;;\n" +
		"esac\n"
	executable = filepath.Join(dir, "aws")
	if err := os.WriteFile(executable, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return executable, dir
}

func headLength(n int) string { return "printf '%s\\n' " + strconv.Itoa(n) }

const copyWhole = `cat "$OBJECT"`

func checkWithAWS(executable string, perRead time.Duration, expected string) (map[string]any, error) {
	checker := newImageChecker(awsS3Fetcher{bucket: s3TestBucket, aws: executable}, steadyClock(), perRead, 30*time.Minute, defaultMaxBytes)
	return checker.checkS3(context.Background(), imageSlot, imageURL, expected)
}

func recordedFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestS3GetReadsTheNamedBytesThroughTheObjectStore(t *testing.T) {
	t.Setenv("AWS_SESSION_TOKEN", "synthetic-session-token")
	t.Setenv("UNRELATED_SECRET_FOR_TEST", "synthetic-unrelated-value")
	executable, dir := standInAWS(t, headLength(len(testImage)), copyWhole)

	record, err := checkWithAWS(executable, 30*time.Second, testDigest)
	if err != nil {
		t.Fatalf("the check failed: %v", err)
	}
	for key, want := range map[string]any{
		"schema": nodeImageSchema, "slot": imageSlot, "method": methodS3Get, "observedByThisRun": true,
		"url": imageURL, "sha256": testDigest, "bytes": int64(len(testImage)),
	} {
		if record[key] != want {
			t.Errorf("record[%s] = %v, want %v", key, record[key], want)
		}
	}
	for _, absent := range []string{"rangeProbe", "rangeSupported", "acceptRanges", "run"} {
		if _, present := record[absent]; present {
			t.Errorf("an s3-get record carries %s, which describes an HTTP server or a cited run", absent)
		}
	}
	if record["qcow2"] == nil {
		t.Error("the record does not describe the qcow2 header")
	}

	head := recordedFile(t, filepath.Join(dir, "args-head-object.log"))
	containsAll(t, head, "s3api\n", "head-object\n", "--bucket\n"+s3TestBucket+"\n", "--key\n"+s3TestKey+"\n",
		"--query\nContentLength\n", "--output\ntext\n", "--no-cli-pager\n")
	cp := recordedFile(t, filepath.Join(dir, "args-cp.log"))
	containsAll(t, cp, "s3\n", "cp\n", "s3://"+s3TestBucket+"/"+s3TestKey+"\n", "-\n", "--only-show-errors\n", "--no-cli-pager\n")

	// The CLI is given the credentials the job assumed and nothing else of the job's environment.
	names := recordedFile(t, filepath.Join(dir, "env-cp.log"))
	containsAll(t, names, "AWS_SESSION_TOKEN\n", "AWS_PAGER\n", "AWS_EC2_METADATA_DISABLED\n", "PATH\n")
	if strings.Contains(names, "UNRELATED_SECRET_FOR_TEST") {
		t.Error("the CLI saw an environment variable the job did not hand it")
	}
}

func TestS3GetRefusesWhatTheNamedBytesAreNot(t *testing.T) {
	other := sumHex([]byte("not the image"))
	for _, test := range []struct {
		name     string
		head, cp string
		expected string
		code     nerrors.Code
		fragment string
	}{
		{"another digest", headLength(len(testImage)), copyWhole, other, nerrors.CodeVerifyFailed, "served sha256 " + testDigest},
		{"more bytes than the object store declared", headLength(len(testImage) - 1), copyWhole, testDigest, nerrors.CodeVerifyFailed, "sent more than its declared"},
		{"fewer bytes than the object store declared", headLength(len(testImage) + 5), copyWhole, testDigest, nerrors.CodeVerifyFailed, "of its declared"},
		{"a size that is not a number", "echo None", copyWhole, testDigest, nerrors.CodeVerifyFailed, "not a byte count"},
		{"an empty object", headLength(0), "true", testDigest, nerrors.CodeVerifyFailed, "no usable Content-Length"},
	} {
		t.Run(test.name, func(t *testing.T) {
			executable, _ := standInAWS(t, test.head, test.cp)
			_, err := checkWithAWS(executable, 30*time.Second, test.expected)
			assertCoded(t, err, test.code, test.fragment)
		})
	}
}

func TestS3GetNeverShowsALogTheBucketARoleOrAnAccount(t *testing.T) {
	denied := "echo 'An error occurred (403) when calling the HeadObject operation: User: " + s3TestRole +
		" is not authorized to perform s3:GetObject on arn:aws:s3:::" + s3TestBucket + "/x in account 123456789012' >&2; exit 254"
	for _, test := range []struct {
		name     string
		head, cp string
		fragment string
	}{
		{"a refused size request", denied, copyWhole, "did not answer a size request"},
		{"a stream that fails", headLength(len(testImage)),
			"head -c 10 \"$OBJECT\"; echo 'boom in " + s3TestBucket + " for 123456789012 as " + s3TestRole + "' >&2; exit 1",
			"failed after 10 of"},
	} {
		t.Run(test.name, func(t *testing.T) {
			executable, _ := standInAWS(t, test.head, test.cp)
			_, err := checkWithAWS(executable, 30*time.Second, testDigest)
			assertCoded(t, err, nerrors.CodeVerifyFailed, test.fragment)
			for _, secret := range []string{s3TestBucket, "123456789012", "assumed-role", "some-session"} {
				if strings.Contains(err.Error(), secret) {
					t.Errorf("the error would put %q in a public log: %v", secret, err)
				}
			}
			if !strings.Contains(err.Error(), "<") {
				t.Errorf("the error shows no sign of redaction: %v", err)
			}
		})
	}
}

func TestS3GetStopsAStreamThatSendsNothing(t *testing.T) {
	// A child of the CLI can hold the pipe open after the CLI is killed, so the stalled read is released by closing
	// the pipe as well.
	// The program's child lives for six seconds, longer than the stop is allowed to take, so a stop that waited
	// for the child would show here.
	executable, _ := standInAWS(t, headLength(len(testImage)), `head -c 20 "$OBJECT"; (sleep 6 &) ; sleep 6`)
	started := time.Now()
	_, err := checkWithAWS(executable, time.Second, testDigest)
	assertCoded(t, err, nerrors.CodeVerifyFailed, "sent nothing for 1s and was stopped")
	if elapsed, limit := time.Since(started), time.Second+cliWaitDelay+1500*time.Millisecond; elapsed > limit {
		t.Errorf("the stalled stream was held for %v, past the 1s inactivity limit plus the %v pipe delay", elapsed, cliWaitDelay)
	}
}

func TestS3GetStopsTheCLIWhenTheRunIsInterrupted(t *testing.T) {
	executable, _ := standInAWS(t, headLength(len(testImage)), "head -c 20 \"$OBJECT\"; exec sleep 30")
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(300*time.Millisecond, cancel)
	checker := newImageChecker(awsS3Fetcher{bucket: s3TestBucket, aws: executable}, steadyClock(), 30*time.Second, 30*time.Minute, defaultMaxBytes)
	started := time.Now()
	_, err := checker.checkS3(ctx, imageSlot, imageURL, testDigest)
	if err == nil {
		t.Fatal("an interrupted check succeeded")
	}
	if elapsed := time.Since(started); elapsed > 5*time.Second {
		t.Errorf("the interrupted check held for %v", elapsed)
	}
}

func TestS3GetRefusesAProgramThatIsNotThere(t *testing.T) {
	_, err := checkWithAWS(filepath.Join(t.TempDir(), "no-such-aws"), 30*time.Second, testDigest)
	assertCoded(t, err, nerrors.CodeVerifyFailed, "could not")
}

func TestS3KeyOf(t *testing.T) {
	good := "https://cdn.example.test/nvkr-packages/os-image/blobs/sha256/" + testDigest
	if key, err := s3KeyOf(good); err != nil || key != s3TestKey {
		t.Fatalf("s3KeyOf(%q) = %q, %v; want %q", good, key, err, s3TestKey)
	}
	for name, raw := range map[string]string{
		"plain http":        "http://cdn.example.test/nvkr-packages/os-image/blobs/sha256/" + testDigest,
		"a query":           good + "?x=1",
		"a fragment":        good + "#x",
		"credentials":       "https://user:pw@cdn.example.test/nvkr-packages/os-image/blobs/sha256/" + testDigest,
		"a percent escape":  "https://cdn.example.test/nvkr-packages/os%2Dimage/blobs/sha256/" + testDigest,
		"an upper-case hex": "https://cdn.example.test/nvkr-packages/os-image/blobs/sha256/" + strings.ToUpper(testDigest),
		"not a blob path":   "https://cdn.example.test/nvkr-packages/os-image/" + testDigest,
		"no prefix":         "https://cdn.example.test/blobs/sha256/" + testDigest,
		"a dot segment":     "https://cdn.example.test/nvkr-packages/../blobs/sha256/" + testDigest[:63],
	} {
		t.Run(name, func(t *testing.T) {
			if key, err := s3KeyOf(raw); err == nil {
				t.Errorf("s3KeyOf(%q) = %q, want a refusal", raw, key)
			}
		})
	}
}

func TestRedactCLI(t *testing.T) {
	text := "denied for " + s3TestRole + " on arn:aws:s3:::" + s3TestBucket + "/key in " + s3TestBucket + " (account 123456789012)\nsecond line"
	got := redactCLI(text, s3TestBucket)
	for _, secret := range []string{s3TestBucket, "123456789012", "assumed-role", "arn:aws"} {
		if strings.Contains(got, secret) {
			t.Errorf("redactCLI left %q in %q", secret, got)
		}
	}
	if strings.Contains(got, "\n") {
		t.Errorf("redactCLI kept a line break: %q", got)
	}
	if long := redactCLI(strings.Repeat("word ", 400), s3TestBucket); len(long) > maxCLIMessage+3 {
		t.Errorf("redactCLI kept %d bytes, want at most %d", len(long), maxCLIMessage+3)
	}
}

// The command reads the object store only for a node image whose verification says s3-get, and needs a bucket then.
func TestNodeImageCommandS3Get(t *testing.T) {
	record := func(method string) map[string]any {
		return substitutionsRecord(nil, replacement(map[string]any{"method": method}, nil))
	}
	run := func(t *testing.T, method string, extra ...string) (int, string, string) {
		t.Helper()
		dir := t.TempDir()
		subs := filepath.Join(dir, "substitutions.json")
		writeJSONFile(t, subs, record(method))
		args := append([]string{"--slot", imageSlot, "--substitutions", subs, "--out", filepath.Join(dir, "check.json")}, extra...)
		return execNodeImage(t, newScripted(), args...)
	}
	original := s3FetcherFor
	t.Cleanup(func() { s3FetcherFor = original })
	var bucketSeen string
	scripted := newScripted(bodyAnswer(testImage))
	s3FetcherFor = func(bucket string) fetcher { bucketSeen = bucket; return scripted }

	t.Run("reads through the object store and says so", func(t *testing.T) {
		code, stdout, stderr := run(t, "s3-get", "--s3-bucket", s3TestBucket)
		if code != 0 {
			t.Fatalf("exit = %d: %s", code, stderr)
		}
		containsAll(t, stdout, "node image ok: "+imageSlot, "read through the object store")
		if bucketSeen != s3TestBucket {
			t.Errorf("the check read from bucket %q, want %q", bucketSeen, s3TestBucket)
		}
		if urls := scripted.urls(); len(urls) != 1 || urls[0] != imageURL {
			t.Errorf("the object store was asked for %v, want exactly the plan's URL once (no range probe)", urls)
		}
	})
	t.Run("needs a bucket", func(t *testing.T) {
		code, _, stderr := run(t, "s3-get")
		if code != 2 || !strings.Contains(stderr, "--s3-bucket") {
			t.Errorf("exit = %d, stderr = %q; want usage error naming --s3-bucket", code, stderr)
		}
	})
	t.Run("refuses a bucket that is not a bucket name", func(t *testing.T) {
		for _, bad := range []string{"Upper", "a", "has space", "-leading", "x;rm", strings.Repeat("a", 64)} {
			code, _, stderr := run(t, "s3-get", "--s3-bucket", bad)
			if code != 2 {
				t.Errorf("--s3-bucket %q: exit = %d (%s), want 2", bad, code, stderr)
			}
		}
	})
	t.Run("an http-get image is not read from the object store", func(t *testing.T) {
		bucketSeen = ""
		code, _, stderr := execNodeImage(t, goodScript(), "--slot", imageSlot, "--url", imageURL, "--sha256", testDigest,
			"--s3-bucket", s3TestBucket, "--out", filepath.Join(t.TempDir(), "check.json"))
		if code != 0 || bucketSeen != "" {
			t.Errorf("exit = %d (%s), bucket used = %q; want an http-get check that never touches the object store", code, stderr, bucketSeen)
		}
	})
}

func TestParseVerificationS3Get(t *testing.T) {
	got, err := parseVerification(decoded(t, map[string]any{"method": "s3-get"}))
	if err != nil || got != (verification{method: methodS3Get}) {
		t.Errorf("verification = %+v, %v; want s3-get", got, err)
	}
	_, err = parseVerification(decoded(t, map[string]any{"method": "s3-get", "bucket": "x"}))
	assertCoded(t, err, nerrors.CodeUnsupported, "takes no other field")
	_, err = parseVerification(decoded(t, map[string]any{"method": "s3-put"}))
	assertCoded(t, err, nerrors.CodeUnsupported, fmt.Sprintf("must be %s, %s or %s", methodGet, methodS3Get, methodReadback))
}
