// Package server is the module over HTTP: health, the hub's /hub/v1 endpoints and the MCP tool. Every door but
// health checks the hub's signed identity first (family-hub docs/CONTRACT.md).
package server

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/devXpro/family-hub/pkg/contract"

	"github.com/devXpro/monobank/internal/core"
)

// Config is what the handler needs.
type Config struct {
	Service  *core.Service
	Verifier *contract.Verifier
	Log      *slog.Logger
	Version  string
}

type server struct {
	svc     *core.Service
	log     *slog.Logger
	version string
}

// New returns the module's HTTP handler.
func New(cfg Config) http.Handler {
	s := &server{svc: cfg.Service, log: cfg.Log, version: cfg.Version}
	if s.log == nil {
		s.log = slog.Default()
	}
	v := cfg.Verifier
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.health)
	// Stateless: a tool runs with the context of its own request, so its caller is that request's identity.
	mcpHandler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return s.mcpServer() },
		&mcp.StreamableHTTPOptions{Stateless: true})
	mux.Handle("/mcp", v.Middleware(contract.ScopeMCP)(mcpHandler))
	mux.Handle("GET "+contract.PathStatus, v.Middleware(contract.ScopeStatus)(http.HandlerFunc(s.status)))
	setup := v.Middleware(contract.ScopeSetup)(http.HandlerFunc(s.setup))
	mux.Handle("GET "+contract.PathSetup, setup)
	mux.Handle("PUT "+contract.PathSetup, setup)
	mux.Handle("DELETE "+contract.PathAccount, v.Middleware(contract.ScopeDelete)(http.HandlerFunc(s.deleteAccount)))
	mux.Handle("GET "+pathUsage, v.Middleware(scopeUsage)(http.HandlerFunc(s.usage)))
	return mux
}

// The hub's usage call (manifest `usage: true`, family-hub docs/CONTRACT.md "Usage"), named here: the pinned
// contract package predates it.
const (
	scopeUsage = "usage"
	pathUsage  = "/hub/v1/usage"
)

// usageAnswer is the answer of GET /hub/v1/usage: bytes per account and the bytes of no one. Sizes only.
type usageAnswer struct {
	Accounts []accountUsage `json:"accounts"`
	Shared   int64          `json:"shared"`
}

type accountUsage struct {
	Account string `json:"account"`
	Bytes   int64  `json:"bytes"`
}

func (s *server) usage(w http.ResponseWriter, r *http.Request) {
	acc, shared, err := s.svc.Usage(r.Context())
	if err != nil {
		s.log.Error("usage failed", "err", err)
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	out := usageAnswer{Accounts: make([]accountUsage, 0, len(acc)), Shared: shared}
	for _, id := range slices.Sorted(maps.Keys(acc)) {
		out.Accounts = append(out.Accounts, accountUsage{Account: id, Bytes: acc[id]})
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *server) health(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	if err := s.svc.Healthy(ctx); err != nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	_, _ = w.Write([]byte("ok"))
}

func (s *server) status(w http.ResponseWriter, r *http.Request) {
	c, _ := contract.ClaimsFromContext(r.Context())
	writeJSON(w, http.StatusOK, s.svc.Status(r.Context(), c.Account))
}

func (s *server) setup(w http.ResponseWriter, r *http.Request) {
	c, _ := contract.ClaimsFromContext(r.Context())
	var (
		st  contract.SetupState
		err error
	)
	if r.Method == http.MethodPut {
		var req contract.SetupRequest
		dec := json.NewDecoder(r.Body)
		dec.DisallowUnknownFields()
		if derr := dec.Decode(&req); derr != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid", "message": "the body is not a setup request"})
			return
		}
		st, err = s.svc.PutSetup(r.Context(), c.Account, req.Values)
	} else {
		st, err = s.svc.Setup(r.Context(), c.Account)
	}
	if errors.Is(err, core.ErrUnknownKey) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid", "message": "unknown setup key"})
		return
	}
	if err != nil {
		s.log.Error("setup failed", "err", err)
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *server) deleteAccount(w http.ResponseWriter, r *http.Request) {
	c, _ := contract.ClaimsFromContext(r.Context())
	if err := s.svc.DeleteAccount(r.Context(), c.Account); err != nil {
		s.log.Error("an account could not be deleted", "err", err)
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	s.log.Info("account deleted")
	w.WriteHeader(http.StatusNoContent)
}

type balanceIn struct{}

func (s *server) mcpServer() *mcp.Server {
	srv := mcp.NewServer(&mcp.Implementation{Name: "monobank", Version: s.version}, nil)
	mcp.AddTool(srv, &mcp.Tool{Name: "card_balance", Title: "Card balance",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
		Description: "The balance of the family's monobank card. Tell it in złoty: balance_pln (own_funds_pln for a " +
			"card with a credit limit), roughly converted by monobank's rate; say the amount in the card's own " +
			"currency only when asked or when there is no złoty amount. Mention a note when there is one."},
		s.toolBalance)
	return srv
}

func (s *server) toolBalance(ctx context.Context, _ *mcp.CallToolRequest, _ balanceIn) (*mcp.CallToolResult, core.Balance, error) {
	c, ok := contract.ClaimsFromContext(ctx)
	if !ok || c.Account == "" {
		return nil, core.Balance{}, errors.New("no verified caller")
	}
	b, err := s.svc.Balance(ctx, c.Account)
	var e *core.Error
	if errors.As(err, &e) {
		return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: e.Words}}}, core.Balance{}, nil
	}
	if err != nil {
		s.log.Error("balance failed", "err", err)
		return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{
			Text: "Something went wrong in the Family Hub. Try again."}}}, core.Balance{}, nil
	}
	return nil, b, nil
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}
