package execution

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/konglong87/super-niuma/internal/permissions"
	"github.com/konglong87/super-niuma/internal/tools"
)

// ToolArtifactRead reads one registered artifact snapshot by reference. It
// exists only when a Request lists artifacts.
const ToolArtifactRead = "super_artifact_read"

// MaxArtifacts bounds the references one Request may carry.
const MaxArtifacts = 32

// ArtifactGrant names one immutable artifact snapshot an attempt may read.
// Ref is id@version; SHA256 and Bytes are what the snapshot held when it was
// registered, and the tool refuses content that differs.
type ArtifactGrant struct {
	Ref    string `json:"ref"`
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Bytes  int64  `json:"bytes"`
}

// ArtifactReader returns the snapshot a reference points at, scoped to the
// request's Scope. Implementations verify the content hash themselves; errors
// are never shown to the model, only mapped to a safe code.
type ArtifactReader interface {
	ReadArtifact(ctx context.Context, scope, ref string) ([]byte, error)
}

// ValidArtifactRef reports whether s has the form id@version, where id is a
// non-empty identifier and version a positive decimal without leading zeros.
func ValidArtifactRef(s string) bool {
	i := strings.LastIndexByte(s, '@')
	if i <= 0 || !validArtifactName(s[:i]) {
		return false
	}
	version, err := strconv.ParseUint(s[i+1:], 10, 64)
	return err == nil && version > 0 && strconv.FormatUint(version, 10) == s[i+1:]
}

func validArtifactName(s string) bool {
	if s == "" || len(s) > maxIdentityBytes {
		return false
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.' || c == ':') {
			return false
		}
	}
	return true
}

func validLowerSHA256(s string) bool {
	if len(s) != 64 {
		return false
	}
	for _, c := range s {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// ValidateArtifactGrants checks a reference list: at most MaxArtifacts, each
// with a well-formed ref, a relative path, a lowercase SHA-256 and a
// non-negative size, and no ref twice.
func ValidateArtifactGrants(grants []ArtifactGrant) error {
	if len(grants) > MaxArtifacts {
		return ErrInvalid
	}
	seen := make(map[string]bool, len(grants))
	for _, g := range grants {
		if !ValidArtifactRef(g.Ref) || seen[g.Ref] || !validRelativePath(g.Path) || !validLowerSHA256(g.SHA256) || g.Bytes < 0 {
			return ErrInvalid
		}
		seen[g.Ref] = true
	}
	return nil
}

type artifactTool struct {
	state  *attemptState
	grants map[string]ArtifactGrant
	desc   string
}

func newArtifactTool(state *attemptState) *artifactTool {
	r := state.request
	grants := make(map[string]ArtifactGrant, len(r.Artifacts))
	var b strings.Builder
	b.WriteString("Read one registered artifact snapshot (read-only, whole content or an error) by its ref. UTF-8 content is returned as is; other content is returned as base64 with encoding and media_type lines. Only these refs may be read:")
	for _, g := range r.Artifacts {
		grants[g.Ref] = g
		fmt.Fprintf(&b, "\n- ref %s path %s bytes %d", g.Ref, g.Path, g.Bytes)
	}
	return &artifactTool{state: state, grants: grants, desc: b.String()}
}

func (t *artifactTool) Name() string        { return ToolArtifactRead }
func (t *artifactTool) Description() string { return t.desc }
func (t *artifactTool) InputSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"ref":{"type":"string"}},"required":["ref"],"additionalProperties":false}`)
}

// The tool enforces its own strict byte limit; see fileTool.
func (t *artifactTool) SkipToolResultBudget() bool { return true }

func (t *artifactTool) Run(ctx context.Context, raw json.RawMessage, _ tools.Context) tools.Result {
	fail := func(err error) tools.Result {
		t.state.fail(err)
		t.state.log(actionToolEnd, errorCode(err))
		return tools.Result{Content: "super tool rejected: " + errorCode(err), IsError: true}
	}
	if err := t.state.authorize(ctx); err != nil {
		return fail(err)
	}
	t.state.log(actionToolStart, codeOK)
	var input struct {
		Ref string `json:"ref"`
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if len(raw) > maxResponseBytes || !utf8.Valid(raw) || decoder.Decode(&input) != nil || decoder.Decode(new(any)) != io.EOF {
		return fail(ErrInvalid)
	}
	grant, ok := t.grant(input.Ref)
	if !ok {
		return fail(codedFailure(CodeArtifactRefused))
	}
	if grant.Bytes > MaxFileBytes {
		return fail(codedFailure(CodeArtifactTooLarge))
	}
	data, err := t.state.request.ArtifactReader.ReadArtifact(ctx, t.state.request.Scope, grant.Ref)
	if err != nil {
		return fail(artifactReadFailure(ctx, err))
	}
	if len(data) > MaxFileBytes {
		return fail(codedFailure(CodeArtifactTooLarge))
	}
	digest := sha256.Sum256(data)
	if int64(len(data)) != grant.Bytes || hex.EncodeToString(digest[:]) != grant.SHA256 {
		return fail(codedFailure(CodeArtifactUnavailable))
	}
	content := string(data)
	if !utf8.Valid(data) {
		// Raw bytes are capped by MaxFileBytes above; the whole base64 result,
		// framing included, must also fit one tool result (MaxResultBytes).
		content = binaryArtifactResult(data)
		if len(content) > MaxResultBytes {
			return fail(codedFailure(CodeArtifactTooLarge))
		}
	}
	if err := t.state.authorize(ctx); err != nil {
		return fail(err)
	}
	t.state.log(actionToolEnd, codeOK)
	return tools.Result{Content: content}
}

// grant finds the granted artifact a ref names. Models often copy a whole line
// of the list ("art-1@1 path report.md bytes 13") instead of the ref alone, so
// when the exact text is not granted its first word is tried. Only a word that
// is itself a granted ref is accepted; nothing else becomes readable.
func (t *artifactTool) grant(ref string) (ArtifactGrant, bool) {
	if g, ok := t.grants[ref]; ok {
		return g, true
	}
	if fields := strings.Fields(ref); len(fields) > 1 {
		g, ok := t.grants[fields[0]]
		return g, ok
	}
	return ArtifactGrant{}, false
}

// binaryArtifactResult labels non-UTF-8 content: the media type is sniffed from
// the bytes by net/http, and the body is their standard base64 encoding.
func binaryArtifactResult(data []byte) string {
	return "encoding: base64\nmedia_type: " + http.DetectContentType(data) + "\n\n" + base64.StdEncoding.EncodeToString(data)
}

// artifactReadFailure maps whatever a reader returned to a safe failure; the
// reader's error text never reaches the model, the diagnostic or the log.
func artifactReadFailure(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return codedFailure(CodeArtifactUnavailable)
}

func registerArtifactTool(registry *tools.Registry, state *attemptState) {
	if len(state.request.Artifacts) == 0 || state.request.ArtifactReader == nil {
		return
	}
	tool := newArtifactTool(state)
	registry.Register(tools.Guard(tool, permissions.Policy{Allow: []string{tool.Name()}, DefaultMode: permissions.ModeDeny}))
}

var _ tools.Tool = (*artifactTool)(nil)
