package server

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devXpro/family-hub/pkg/conformance"
	"github.com/devXpro/family-hub/pkg/contract"

	"github.com/devXpro/monobank/internal/bank"
	"github.com/devXpro/monobank/internal/core"
	"github.com/devXpro/monobank/internal/store"
	"github.com/devXpro/monobank/internal/vault"
)

const issuer = "https://hub.test"

type rig struct {
	ts     *httptest.Server
	signer *contract.Signer
}

func start(t *testing.T) *rig {
	t.Helper()
	monobank := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/bank/currency":
			_, _ = w.Write([]byte(`[{"currencyCodeA":985,"currencyCodeB":980,"date":1,"rateCross":11.4}]`))
		case r.URL.Path == "/personal/client-info" && r.Header.Get("X-Token") == "good":
			_, _ = w.Write([]byte(`{"name":"Somebody","accounts":[{"id":"a1","balance":114057,"type":"white","currencyCode":980,"maskedPan":["537541******1234"]}]}`))
		default:
			w.WriteHeader(http.StatusForbidden)
		}
	}))
	t.Cleanup(monobank.Close)
	_, key, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	signer := contract.NewSigner(key)
	jwks := filepath.Join(t.TempDir(), "identity.jwks")
	require.NoError(t, os.WriteFile(jwks, signer.JWKS(), 0o600))
	v, err := contract.NewVerifier(contract.VerifierConfig{JWKSFile: jwks, Issuer: issuer, ModuleID: "monobank"})
	require.NoError(t, err)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	svc, err := core.New(core.Config{Store: store.NewMemory(), Bank: &bank.Client{BaseURL: monobank.URL, HTTP: monobank.Client()},
		KEK: vault.NewDataKey(), Log: log})
	require.NoError(t, err)
	ts := httptest.NewServer(New(Config{Service: svc, Verifier: v, Log: log, Version: "test"}))
	t.Cleanup(ts.Close)
	return &rig{ts: ts, signer: signer}
}

func manifest(t *testing.T) contract.Manifest {
	t.Helper()
	data, err := os.ReadFile("../../" + contract.ManifestFile)
	require.NoError(t, err)
	m, err := contract.Parse(data)
	require.NoError(t, err)
	require.Empty(t, contract.Validate(m))
	df, err := os.ReadFile("../../Dockerfile")
	require.NoError(t, err)
	require.Empty(t, contract.ValidateDockerfile(df, m))
	return m
}

func TestConformance(t *testing.T) {
	r := start(t)
	m := manifest(t)
	assert.True(t, m.Usage, "the module reports its usage per family")
	rep := conformance.Run(context.Background(), conformance.Config{BaseURL: r.ts.URL, Manifest: m, Signer: r.signer, Issuer: issuer})
	assert.True(t, rep.OK(), rep.String())
	for _, check := range []string{"usage: report", "refuse: unsigned usage", "refuse: wrong scope on usage", "refuse: usage with a person"} {
		assert.Contains(t, rep.String(), check, "the suite checked the usage door")
	}
}

func (r *rig) do(t *testing.T, acc, scope, method, path string, body any) (int, []byte) {
	t.Helper()
	var raw []byte
	if body != nil {
		var err error
		raw, err = json.Marshal(body)
		require.NoError(t, err)
	}
	req, err := http.NewRequest(method, r.ts.URL+path, bytes.NewReader(raw))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	client := contract.ClientChatGPT
	if scope != contract.ScopeMCP {
		client = contract.ClientHub
	}
	now := time.Now().Unix()
	tok, err := r.signer.Sign(contract.IdentityClaims{Issuer: issuer, Audience: "monobank", Subject: "per_kid", Account: acc,
		Client: client, Scope: scope, Name: "Kid", Role: "member", IssuedAt: now, ExpiresAt: now + 60, ID: rand.Text(),
		Method: method, Target: req.URL.RequestURI(), BodyHash: contract.BodyHash(raw)})
	require.NoError(t, err)
	req.Header.Set(contract.IdentityHeader, tok)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	out, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp.StatusCode, out
}

// callBalance calls card_balance over MCP and returns the tool result.
func (r *rig) callBalance(t *testing.T, acc string) map[string]any {
	t.Helper()
	code, body := r.do(t, acc, contract.ScopeMCP, http.MethodPost, "/mcp", map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": "card_balance", "arguments": map[string]any{}}})
	require.Equal(t, http.StatusOK, code, string(body))
	s := string(body)
	if i := strings.Index(s, "data: "); i >= 0 { // an SSE answer
		s = strings.TrimSpace(strings.SplitN(s[i+len("data: "):], "\n", 2)[0])
	}
	var msg struct {
		Result map[string]any `json:"result"`
	}
	require.NoError(t, json.Unmarshal([]byte(s), &msg), s)
	return msg.Result
}

func TestSetupAndBalance(t *testing.T) {
	r := start(t)

	res := r.callBalance(t, "acc_fam")
	assert.Equal(t, true, res["isError"])
	assert.Contains(t, res["content"].([]any)[0].(map[string]any)["text"], "not set up")

	code, body := r.do(t, "acc_fam", contract.ScopeSetup, http.MethodPut, contract.PathSetup,
		map[string]any{"values": map[string]string{"token": "bad", "card": "1234"}})
	require.Equal(t, http.StatusOK, code)
	assert.JSONEq(t, `{"fields":{"token":true,"card":true},"configured":false,"error":"invalid_token"}`, string(body))

	code, body = r.do(t, "acc_fam", contract.ScopeSetup, http.MethodPut, contract.PathSetup,
		map[string]any{"values": map[string]string{"token": "good"}})
	require.Equal(t, http.StatusOK, code)
	assert.JSONEq(t, `{"fields":{"token":true,"card":true},"configured":true}`, string(body))
	assert.NotContains(t, string(body), "good", "values are never echoed")

	code, _ = r.do(t, "acc_fam", contract.ScopeSetup, http.MethodPut, contract.PathSetup,
		map[string]any{"values": map[string]string{"iban": "x"}})
	assert.Equal(t, http.StatusBadRequest, code)

	code, body = r.do(t, "acc_fam", contract.ScopeStatus, http.MethodGet, contract.PathStatus, nil)
	require.Equal(t, http.StatusOK, code)
	assert.JSONEq(t, `{"configured":true,"healthy":true}`, string(body))

	res = r.callBalance(t, "acc_fam")
	assert.NotEqual(t, true, res["isError"])
	b := res["structuredContent"].(map[string]any)
	// Kopecks must pass the output schema: a whole-hryvnia balance hid the "integer" schema bug in v1.0.0.
	assert.InDelta(t, 100.05, b["balance_pln"], 0.001)
	assert.InDelta(t, 1140.57, b["balance"], 0.001)
	assert.Equal(t, "UAH", b["currency"])
	assert.Equal(t, "*1234", b["card"])

	// Another family sees nothing of it.
	res = r.callBalance(t, "acc_other")
	assert.Equal(t, true, res["isError"])
}
