//go:build darwin || linux

package execution

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/konglong87/super-niuma/internal/anthropic"
	"github.com/konglong87/super-niuma/internal/query"
)

type fakeArtifactReader struct {
	mu     sync.Mutex
	data   map[string][]byte
	err    error
	calls  []string
	scopes []string
}

func (f *fakeArtifactReader) ReadArtifact(ctx context.Context, scope, ref string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, ref)
	f.scopes = append(f.scopes, scope)
	if f.err != nil {
		return nil, f.err
	}
	return f.data[ref], nil
}

func grantFor(ref, path string, content []byte) ArtifactGrant {
	sum := sha256.Sum256(content)
	return ArtifactGrant{Ref: ref, Path: path, SHA256: hex.EncodeToString(sum[:]), Bytes: int64(len(content))}
}

func artifactRequest(t *testing.T, content string) (Request, *fakeArtifactReader) {
	t.Helper()
	req := fixtureRequest(t)
	req.Scope = "scope-1"
	g := grantFor("art-1@1", "artifacts/report.md", []byte(content))
	req.Artifacts = []ArtifactGrant{g}
	reader := &fakeArtifactReader{data: map[string][]byte{"art-1@1": []byte(content), "art-2@1": []byte("not granted")}}
	req.ArtifactReader = reader
	return req, reader
}

// callArtifactTool runs an attempt whose first model turn calls the tool and
// whose second ends the attempt, returning the tools offered in turn one and
// the tool result text the model saw in turn two (empty when the attempt ended).
func callArtifactTool(t *testing.T, req Request, input string) (res Result, err error, tools []string, seen string) {
	t.Helper()
	turn := 0
	r := fixtureRunner(t, func() query.MessageStreamer {
		return streamFunc(func(c context.Context, q anthropic.MessagesRequest, cb anthropic.StreamCallbacks) (*anthropic.StreamResult, error) {
			turn++
			if turn == 1 {
				for _, tool := range q.Tools {
					tools = append(tools, tool.Name)
				}
				return toolResult(ToolArtifactRead, input), nil
			}
			last := q.Messages[len(q.Messages)-1]
			for _, b := range last.Content {
				seen += b.Content
			}
			return respond(cb, textResult("Done."))
		})
	})
	res, err = r.Execute(context.Background(), req)
	return
}

func TestArtifactToolReadsListedRefAndCountsAsToolCallAndTurn(t *testing.T) {
	req, reader := artifactRequest(t, "snapshot body")
	budget := &fakeBudget{}
	req.Budget = budget
	res, err, tools, seen := callArtifactTool(t, req, `{"ref":"art-1@1"}`)
	if err != nil {
		t.Fatal(err)
	}
	if res.ToolCalls != 1 || len(budget.reserved) != 2 {
		t.Fatalf("tool calls %d, model turns %d", res.ToolCalls, len(budget.reserved))
	}
	if !strings.Contains(seen, "snapshot body") {
		t.Fatalf("model did not receive the snapshot: %q", seen)
	}
	if len(reader.calls) != 1 || reader.calls[0] != "art-1@1" || reader.scopes[0] != "scope-1" {
		t.Fatalf("reader calls %v scopes %v", reader.calls, reader.scopes)
	}
	found := false
	for _, name := range tools {
		found = found || name == ToolArtifactRead
	}
	if !found {
		t.Fatalf("tool not offered: %v", tools)
	}
}

func TestArtifactToolListsGrantsInDescription(t *testing.T) {
	req, _ := artifactRequest(t, "snapshot body")
	state := &attemptState{request: req}
	d := newArtifactTool(state).Description()
	for _, want := range []string{"art-1@1", "artifacts/report.md", fmt.Sprint(len("snapshot body"))} {
		if !strings.Contains(d, want) {
			t.Errorf("description %q lacks %q", d, want)
		}
	}
}

func TestArtifactToolAbsentWithoutArtifacts(t *testing.T) {
	req := fixtureRequest(t)
	req.Scope = "scope-1"
	var offered []string
	r := fixtureRunner(t, func() query.MessageStreamer {
		return streamFunc(func(c context.Context, q anthropic.MessagesRequest, cb anthropic.StreamCallbacks) (*anthropic.StreamResult, error) {
			for _, tool := range q.Tools {
				offered = append(offered, tool.Name)
			}
			return respond(cb, textResult("Done."))
		})
	})
	if _, err := r.Execute(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	for _, name := range offered {
		if name == ToolArtifactRead {
			t.Fatalf("tool offered without artifacts: %v", offered)
		}
	}
	// An empty reader with no refs registers nothing either.
	req.ArtifactReader = &fakeArtifactReader{}
	offered = nil
	if _, err := r.Execute(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	for _, name := range offered {
		if name == ToolArtifactRead {
			t.Fatalf("tool offered without artifacts: %v", offered)
		}
	}
}

func TestArtifactToolRefusesUnlistedRefWithoutReading(t *testing.T) {
	req, reader := artifactRequest(t, "snapshot body")
	res, err, _, seen := callArtifactTool(t, req, `{"ref":"art-2@1"}`)
	if !errors.Is(err, ErrFailed) || FailureCode(err) != string(CodeArtifactRefused) {
		t.Fatalf("err=%v code=%q", err, FailureCode(err))
	}
	if len(reader.calls) != 0 {
		t.Fatalf("reader called for an unlisted ref: %v", reader.calls)
	}
	if res.Diagnostic == nil || res.Diagnostic.Code != CodeArtifactRefused || strings.Contains(seen, "artifacts/") {
		t.Fatalf("diagnostic=%+v seen=%q", res.Diagnostic, seen)
	}
	// A listed ref at a different version is also not granted.
	res, err, _, _ = callArtifactTool(t, req, `{"ref":"art-1@2"}`)
	if FailureCode(err) != string(CodeArtifactRefused) || len(reader.calls) != 0 {
		t.Fatalf("version mismatch: err=%v calls=%v", err, reader.calls)
	}
}

// A model that copies a whole line of the ref list still reads the listed
// artifact, but a line that starts with an ungranted ref reads nothing.
func TestArtifactToolAcceptsWholeListLineOfGrantedRef(t *testing.T) {
	req, reader := artifactRequest(t, "snapshot body")
	res, err, _, seen := callArtifactTool(t, req, `{"ref":"art-1@1 path artifacts/report.md bytes 13"}`)
	if err != nil || res.ToolCalls != 1 || !strings.Contains(seen, "snapshot body") {
		t.Fatalf("err=%v calls=%d seen=%q", err, res.ToolCalls, seen)
	}
	if len(reader.calls) != 1 || reader.calls[0] != "art-1@1" {
		t.Fatalf("reader calls %v", reader.calls)
	}
	_, err, _, _ = callArtifactTool(t, req, `{"ref":"art-2@1 path artifacts/report.md bytes 13"}`)
	if FailureCode(err) != string(CodeArtifactRefused) || len(reader.calls) != 1 {
		t.Fatalf("ungranted first word: err=%v calls=%v", err, reader.calls)
	}
}

func TestArtifactToolRejectsMalformedInput(t *testing.T) {
	for _, input := range []string{`{}`, `{"ref":"art-1@1","path":"x"}`, `{"ref":"art-1@1","content":"x"}`, `{"ref":1}`, `{"ref":"art-1@1"} {}`} {
		req, reader := artifactRequest(t, "body")
		_, err, _, _ := callArtifactTool(t, req, input)
		if err == nil || len(reader.calls) != 0 {
			t.Errorf("input %s: err=%v calls=%v", input, err, reader.calls)
		}
	}
}

func TestArtifactToolNeverWritesTheWorkspace(t *testing.T) {
	req, _ := artifactRequest(t, "snapshot body")
	if _, err, _, _ := callArtifactTool(t, req, `{"ref":"art-1@1"}`); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(req.Workspace, "artifacts", "report.md")); err == nil {
		t.Fatal("reading a snapshot wrote into the workspace")
	}
	if entries, err := os.ReadDir(req.Workspace); err != nil || len(entries) != 0 {
		t.Fatalf("workspace changed: %v %v", entries, err)
	}
}

func TestArtifactToolEnforcesSizeLimitWithoutTruncating(t *testing.T) {
	big := strings.Repeat("a", MaxFileBytes+1)
	t.Run("granted size over the limit is refused before reading", func(t *testing.T) {
		req, reader := artifactRequest(t, "x")
		req.Artifacts = []ArtifactGrant{grantFor("art-1@1", "artifacts/report.md", []byte(big))}
		_, err, _, _ := callArtifactTool(t, req, `{"ref":"art-1@1"}`)
		if FailureCode(err) != string(CodeArtifactTooLarge) || len(reader.calls) != 0 {
			t.Fatalf("err=%v calls=%v", err, reader.calls)
		}
	})
	t.Run("reader content over the limit is an error", func(t *testing.T) {
		req, reader := artifactRequest(t, "x")
		reader.data["art-1@1"] = []byte(big)
		_, err, _, seen := callArtifactTool(t, req, `{"ref":"art-1@1"}`)
		if FailureCode(err) != string(CodeArtifactTooLarge) || seen != "" {
			t.Fatalf("err=%v seen=%d bytes", err, len(seen))
		}
	})
	t.Run("exactly the limit is allowed", func(t *testing.T) {
		exact := strings.Repeat("b", MaxFileBytes)
		req, _ := artifactRequest(t, exact)
		_, err, _, seen := callArtifactTool(t, req, `{"ref":"art-1@1"}`)
		if err != nil || len(seen) != MaxFileBytes {
			t.Fatalf("err=%v seen=%d", err, len(seen))
		}
	})
}

func TestArtifactToolMapsReaderErrorsToSafeCode(t *testing.T) {
	secret := "open /home/someone/state/artifacts/secret-token: permission denied"
	for name, readerErr := range map[string]error{
		"plain":     errors.New(secret),
		"wrapped":   fmt.Errorf("store: %w", errors.New(secret)),
		"not found": os.ErrNotExist,
	} {
		t.Run(name, func(t *testing.T) {
			req, reader := artifactRequest(t, "body")
			reader.err = readerErr
			res, err, _, seen := callArtifactTool(t, req, `{"ref":"art-1@1"}`)
			if FailureCode(err) != string(CodeArtifactUnavailable) {
				t.Fatalf("code=%q err=%v", FailureCode(err), err)
			}
			dump := fmt.Sprint(err, res.Diagnostic, seen)
			if strings.Contains(dump, "secret-token") || strings.Contains(dump, "/home/") {
				t.Fatalf("reader error text leaked: %s", dump)
			}
		})
	}
}

func TestArtifactToolRejectsContentThatDiffersFromTheGrant(t *testing.T) {
	for name, mutate := range map[string]func(*Request, *fakeArtifactReader){
		"other bytes":  func(_ *Request, r *fakeArtifactReader) { r.data["art-1@1"] = []byte("snapshot BODY") },
		"other length": func(_ *Request, r *fakeArtifactReader) { r.data["art-1@1"] = []byte("short") },
		"missing":      func(_ *Request, r *fakeArtifactReader) { delete(r.data, "art-1@1") },
	} {
		t.Run(name, func(t *testing.T) {
			req, reader := artifactRequest(t, "snapshot body")
			mutate(&req, reader)
			_, err, _, _ := callArtifactTool(t, req, `{"ref":"art-1@1"}`)
			if FailureCode(err) != string(CodeArtifactUnavailable) {
				t.Fatalf("code=%q err=%v", FailureCode(err), err)
			}
		})
	}
}

// pngBytes starts with the PNG signature; the 0x89 lead byte is not valid UTF-8.
func pngBytes(n int) []byte {
	b := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}
	return append(b, bytes.Repeat([]byte{'a'}, n-len(b))...)
}

func TestArtifactToolReturnsBinaryAsBase64WithMediaType(t *testing.T) {
	png := pngBytes(64)
	req, _ := artifactRequest(t, string(png))
	_, err, _, seen := callArtifactTool(t, req, `{"ref":"art-1@1"}`)
	if err != nil {
		t.Fatal(err)
	}
	header, body, ok := strings.Cut(seen, "\n\n")
	if !ok || header != "encoding: base64\nmedia_type: image/png" {
		t.Fatalf("header %q ok=%v", header, ok)
	}
	got, err := base64.StdEncoding.DecodeString(body)
	if err != nil || !bytes.Equal(got, png) {
		t.Fatalf("decoded body differs: err=%v", err)
	}
}

func TestArtifactToolKeepsUTF8AboveBinaryLimitAsText(t *testing.T) {
	text := strings.Repeat("é", MaxResultBytes)
	req, _ := artifactRequest(t, text)
	_, err, _, seen := callArtifactTool(t, req, `{"ref":"art-1@1"}`)
	if err != nil || seen != text {
		t.Fatalf("err=%v seen=%d bytes, want the text unchanged", err, len(seen))
	}
}

// The image/png framing ("encoding: base64\nmedia_type: image/png\n\n") is 40
// bytes, so the largest PNG whose whole result fits MaxResultBytes is 12258 raw
// bytes; MaxFileBytes is not the binding bound here.
func TestArtifactToolBinaryLimitIsTheSmallerBound(t *testing.T) {
	const limit = 12258
	if got := len("encoding: base64\nmedia_type: image/png\n\n") + base64.StdEncoding.EncodedLen(limit); got != MaxResultBytes {
		t.Fatalf("framing arithmetic: result of %d bytes, want %d", got, MaxResultBytes)
	}
	t.Run("exactly the limit is returned as base64", func(t *testing.T) {
		req, _ := artifactRequest(t, string(pngBytes(limit)))
		_, err, _, seen := callArtifactTool(t, req, `{"ref":"art-1@1"}`)
		_, body, _ := strings.Cut(seen, "\n\n")
		if err != nil || len(seen) > MaxResultBytes {
			t.Fatalf("err=%v seen=%d bytes", err, len(seen))
		}
		if got, err := base64.StdEncoding.DecodeString(body); err != nil || len(got) != limit {
			t.Fatalf("decoded %d bytes, err=%v", len(got), err)
		}
	})
	t.Run("one byte over the limit is too large", func(t *testing.T) {
		req, _ := artifactRequest(t, string(pngBytes(limit+1)))
		_, err, _, seen := callArtifactTool(t, req, `{"ref":"art-1@1"}`)
		if FailureCode(err) != string(CodeArtifactTooLarge) || seen != "" {
			t.Fatalf("err=%v seen=%d bytes", err, len(seen))
		}
	})
}

func TestArtifactToolBinaryHashMismatchStillFails(t *testing.T) {
	png := pngBytes(64)
	flipped := append([]byte(nil), png...)
	flipped[len(flipped)-1] ^= 0xff
	for name, served := range map[string][]byte{"other bytes": flipped, "other length": png[:len(png)-1]} {
		t.Run(name, func(t *testing.T) {
			req, reader := artifactRequest(t, string(png))
			reader.data["art-1@1"] = served
			_, err, _, seen := callArtifactTool(t, req, `{"ref":"art-1@1"}`)
			if FailureCode(err) != string(CodeArtifactUnavailable) || seen != "" {
				t.Fatalf("code=%q seen=%d bytes", FailureCode(err), len(seen))
			}
		})
	}
}

func TestArtifactToolReaderCancellationKeepsContextError(t *testing.T) {
	req, reader := artifactRequest(t, "body")
	reader.err = context.Canceled
	_, err, _, _ := callArtifactTool(t, req, `{"ref":"art-1@1"}`)
	if err == nil || FailureCode(err) == string(CodeArtifactUnavailable) {
		t.Fatalf("cancellation reported as reader failure: %v", err)
	}
}

func TestArtifactRequestValidation(t *testing.T) {
	ok := grantFor("art-1@1", "artifacts/report.md", []byte("x"))
	with := func(f func(*ArtifactGrant)) []ArtifactGrant { g := ok; f(&g); return []ArtifactGrant{g} }
	many := make([]ArtifactGrant, MaxArtifacts+1)
	for i := range many {
		many[i] = grantFor(fmt.Sprintf("art-%d@1", i), fmt.Sprintf("artifacts/f%d.md", i), []byte("x"))
	}
	cases := map[string][]ArtifactGrant{
		"too many":         many,
		"no version":       with(func(g *ArtifactGrant) { g.Ref = "art-1" }),
		"zero version":     with(func(g *ArtifactGrant) { g.Ref = "art-1@0" }),
		"leading zero":     with(func(g *ArtifactGrant) { g.Ref = "art-1@01" }),
		"negative version": with(func(g *ArtifactGrant) { g.Ref = "art-1@-1" }),
		"empty id":         with(func(g *ArtifactGrant) { g.Ref = "@1" }),
		"absolute path":    with(func(g *ArtifactGrant) { g.Path = "/etc/passwd" }),
		"parent path":      with(func(g *ArtifactGrant) { g.Path = "../x" }),
		"hidden path":      with(func(g *ArtifactGrant) { g.Path = ".git/config" }),
		"upper sha":        with(func(g *ArtifactGrant) { g.SHA256 = strings.ToUpper(g.SHA256) }),
		"short sha":        with(func(g *ArtifactGrant) { g.SHA256 = g.SHA256[:63] }),
		"negative bytes":   with(func(g *ArtifactGrant) { g.Bytes = -1 }),
		"duplicate ref":    {ok, ok},
	}
	for name, grants := range cases {
		if err := ValidateArtifactGrants(grants); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: err=%v", name, err)
		}
	}
	if err := ValidateArtifactGrants(many[:MaxArtifacts]); err != nil {
		t.Errorf("exactly %d refs: %v", MaxArtifacts, err)
	}
	if err := ValidateArtifactGrants(nil); err != nil {
		t.Errorf("none: %v", err)
	}

	req, _ := artifactRequest(t, "x")
	r := fixtureRunner(t, func() query.MessageStreamer { t.Fatal("model reached with an invalid request"); return nil })
	for name, mutate := range map[string]func(*Request){
		"no reader": func(r *Request) { r.ArtifactReader = nil },
		"no scope":  func(r *Request) { r.Scope = "" },
		"bad grant": func(r *Request) { r.Artifacts = with(func(g *ArtifactGrant) { g.Bytes = -1 }) },
	} {
		bad := req
		mutate(&bad)
		if _, err := r.Execute(context.Background(), bad); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: err=%v", name, err)
		}
	}
}
