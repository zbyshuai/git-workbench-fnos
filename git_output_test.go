package main

import (
	"io"
	"strings"
	"testing"
)

func TestGitOutputCapsStreamCopiedFromPipe(t *testing.T) {
	const extra = 4096
	limitCalls := 0
	output := gitOutput{onLimit: func() { limitCalls++ }}
	// Expose only Reader, as with a pipe whose writes must pass the limit.
	input := struct{ io.Reader }{strings.NewReader(strings.Repeat("x", gitLimit+extra))}
	written, err := io.Copy(&output, input)
	if err != nil || written != int64(gitLimit+extra) {
		t.Fatalf("copy failed: %d bytes, %v", written, err)
	}
	if output.buffer.Len() != gitLimit || !output.cut || limitCalls != 1 {
		t.Fatalf("wanted one cutoff at %d bytes, got %d bytes, cut=%t, calls=%d",
			gitLimit, output.buffer.Len(), output.cut, limitCalls)
	}
}
