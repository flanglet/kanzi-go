/*
Copyright 2011-2026 Frederic Langlet
Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
you may obtain a copy of the License at

                http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package main

import (
	"bytes"
	"context"
	"errors"
	kanzi "github.com/flanglet/kanzi-go/v2"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// Execute the actual CLI entry point in a subprocess so os.Exit and argument
// parsing are tested without terminating the parent test process.
func TestCLIProcess(t *testing.T) {
	if os.Getenv("KANZI_CLI_TEST_HELPER") != "1" {
		return
	}
	for i, arg := range os.Args {
		if arg == "--" {
			os.Args = append([]string{"kanzi"}, os.Args[i+1:]...)
			main()
			return
		}
	}
	t.Fatal("missing subprocess argument separator")
}

func runCLI(t *testing.T, want int, args ...string) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, exe, append([]string{"-test.run=^TestCLIProcess$", "--"}, args...)...)
	command.Env = append(os.Environ(), "KANZI_CLI_TEST_HELPER=1")
	output, err := command.CombinedOutput()
	if ctx.Err() != nil {
		t.Fatalf("CLI timed out: %s", output)
	}
	code := 0
	if err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			t.Fatalf("start CLI: %v", err)
		}
		code = exit.ExitCode()
	}
	if code != want {
		t.Fatalf("CLI %v exit=%d want=%d: %s", args, code, want, output)
	}
}

func TestCLIRoundTripAndOverwrite(t *testing.T) {
	dir := t.TempDir()
	input := filepath.Join(dir, "input.bin")
	archive := filepath.Join(dir, "archive.knz")
	output := filepath.Join(dir, "output.bin")
	data := bytes.Repeat([]byte("CLI integration data é€😀\n"), 4096)
	if err := os.WriteFile(input, data, 0600); err != nil {
		t.Fatal(err)
	}
	runCLI(t, 0, "-c", "--input="+input, "--output="+archive, "--transform=LZ", "--entropy=HUFFMAN", "--block=16k", "--jobs=2", "--checksum=32", "--verbose=0")
	encoded, err := os.ReadFile(archive)
	if err != nil {
		t.Fatal(err)
	}
	runCLI(t, 0, "-d", "--input="+archive, "--output="+output, "--jobs=2", "--verbose=0")
	got, err := os.ReadFile(output)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("roundtrip mismatch: %v", err)
	}
	// Refusal must preserve an existing compressed file and an existing decoded file.
	runCLI(t, kanzi.ERR_OVERWRITE_FILE, "-c", "--input="+input, "--output="+archive, "--verbose=0")
	got, err = os.ReadFile(archive)
	if err != nil || !bytes.Equal(got, encoded) {
		t.Fatalf("archive modified on overwrite refusal: %v", err)
	}
	marker := []byte("preserve existing output")
	if err := os.WriteFile(output, marker, 0600); err != nil {
		t.Fatal(err)
	}
	runCLI(t, kanzi.ERR_OVERWRITE_FILE, "-d", "--input="+archive, "--output="+output, "--verbose=0")
	got, err = os.ReadFile(output)
	if err != nil || !bytes.Equal(got, marker) {
		t.Fatalf("output modified on overwrite refusal: %v", err)
	}
	runCLI(t, 0, "-d", "--input="+archive, "--output="+output, "--force", "--verbose=0")
	got, err = os.ReadFile(output)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("forced decompression mismatch: %v", err)
	}
	got, err = os.ReadFile(input)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("source changed: %v", err)
	}
}

func TestCLICorruptInputAndExitCodes(t *testing.T) {
	dir := t.TempDir()
	input := filepath.Join(dir, "corrupt.knz")
	output := filepath.Join(dir, "decoded")
	invalid := bytes.Repeat([]byte("invalid stream header"), 8)
	if err := os.WriteFile(input, invalid, 0600); err != nil {
		t.Fatal(err)
	}
	runCLI(t, kanzi.ERR_INVALID_FILE, "-d", "--input="+input, "--output="+output, "--rm", "--verbose=0")
	got, err := os.ReadFile(input)
	if err != nil || !bytes.Equal(got, invalid) {
		t.Fatalf("corrupt input changed: %v", err)
	}
	runCLI(t, kanzi.ERR_OPEN_FILE, "-d", "--input="+filepath.Join(dir, "missing.knz"), "--output="+filepath.Join(dir, "missing-output"), "--verbose=0")
}
