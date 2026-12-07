package web

import (
	"context"
	"encoding/json"
	"errors"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ricardo-duarte-av/recomps-ai-bot/internal/oses"
	"github.com/ricardo-duarte-av/recomps-ai-bot/internal/store"
)

// Editor connects the page's editing to the bot. Editing is off when nil.
type Editor interface {
	// WebCanEdit reports whether userID may edit entries now.
	WebCanEdit(ctx context.Context, userID string) bool
	// WebSignedIn is told when userID used a sign-in link.
	WebSignedIn(ctx context.Context, userID string)
	// WebEdited is told what userID changed.
	WebEdited(ctx context.Context, userID string, before, after store.Entry)
}

const sessionCookie = "recomps_session"

// Limits on edited entries.
const (
	maxGames       = 50
	maxTitleLen    = 200
	maxSystemLen   = 100
	maxRequestBody = 64 << 10
)

// editRoutes adds the sign-in and editing endpoints.
func (s *Server) editRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/me", s.serveMe)
	mux.HandleFunc("POST /api/login", s.mutation(s.serveLogin))
	mux.HandleFunc("POST /api/logout", s.mutation(s.serveLogout))
	mux.HandleFunc("GET /api/entry", s.serveEntry)
	mux.HandleFunc("POST /api/entry", s.mutation(s.serveEdit))
}

// mutation guards a state-changing endpoint against cross-site requests: the
// body must be JSON (which a cross-site form can't send) and the Origin, when
// the browser sends one, must be the page's own.
func (s *Server) mutation(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.editor == nil {
			http.NotFound(w, r)
			return
		}
		if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt != "application/json" {
			jsonError(w, http.StatusUnsupportedMediaType, "expected JSON")
			return
		}
		if origin := r.Header.Get("Origin"); origin != "" {
			u, err := url.Parse(origin)
			if err != nil || !(strings.EqualFold(u.Host, r.Host) || s.publicHost != "" && strings.EqualFold(u.Host, s.publicHost)) {
				jsonError(w, http.StatusForbidden, "cross-site request")
				return
			}
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxRequestBody)
		next(w, r)
	}
}

func jsonError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// user returns who is signed in, or "".
func (s *Server) user(r *http.Request) string {
	if s.editor == nil {
		return ""
	}
	c, err := r.Cookie(sessionCookie)
	if err != nil || c.Value == "" {
		return ""
	}
	u, err := s.store.SessionUser(r.Context(), c.Value)
	if err != nil {
		if !errors.Is(err, store.ErrInvalidToken) {
			s.log.Err(err).Msg("Failed to look up web session")
		}
		return ""
	}
	return u
}

func (s *Server) setSessionCookie(w http.ResponseWriter, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Value: value, Path: "/", MaxAge: maxAge,
		HttpOnly: true, Secure: s.secure, SameSite: http.SameSiteStrictMode,
	})
}

// serveMe says whether editing is on and who is signed in.
func (s *Server) serveMe(w http.ResponseWriter, r *http.Request) {
	resp := map[string]any{"editing": s.editor != nil}
	if u := s.user(r); u != "" {
		resp["user"] = u
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) serveLogin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Token == "" {
		jsonError(w, http.StatusBadRequest, "missing token")
		return
	}
	session, userID, err := s.store.RedeemLoginToken(r.Context(), req.Token)
	if errors.Is(err, store.ErrInvalidToken) {
		jsonError(w, http.StatusUnauthorized, "This sign-in link was already used or has expired. Ask the bot for a new one.")
		return
	} else if err != nil {
		s.log.Err(err).Msg("Failed to redeem web login token")
		jsonError(w, http.StatusInternalServerError, "database error")
		return
	}
	s.setSessionCookie(w, session, int(store.SessionTTL/time.Second))
	s.log.Info().Str("user", userID).Msg("Signed in to the web page")
	go s.editor.WebSignedIn(s.background(), userID)
	writeJSON(w, http.StatusOK, map[string]string{"user": userID})
}

func (s *Server) serveLogout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil && c.Value != "" {
		if err := s.store.EndSession(r.Context(), c.Value); err != nil {
			s.log.Err(err).Msg("Failed to end web session")
		}
	}
	s.setSessionCookie(w, "", -1)
	writeJSON(w, http.StatusOK, map[string]string{})
}

// background is a context for telling the bot about a change after the
// response is sent.
func (s *Server) background() context.Context {
	ctx, cancel := context.WithTimeout(s.log.WithContext(context.Background()), time.Minute)
	time.AfterFunc(time.Minute, cancel)
	return ctx
}

// platform is a target platform as offered in the edit form.
type platform struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// serveEntry returns an entry as stored, with the choices the edit form offers.
func (s *Server) serveEntry(w http.ResponseWriter, r *http.Request) {
	if s.user(r) == "" {
		jsonError(w, http.StatusUnauthorized, "not signed in")
		return
	}
	e, err := s.store.GetByRepo(r.Context(), r.URL.Query().Get("url"))
	if err != nil {
		s.log.Err(err).Msg("Failed to load entry for editing")
		jsonError(w, http.StatusInternalServerError, "database error")
		return
	} else if e == nil {
		jsonError(w, http.StatusNotFound, "That repository isn't in the list (anymore).")
		return
	}
	platforms := make([]platform, len(oses.All))
	for i, os := range oses.All {
		platforms[i] = platform{ID: os, Name: oses.Display(os)}
	}
	if e.OSes == nil {
		e.OSes = []string{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"entry": e, "platforms": platforms, "kinds": store.Kinds})
}

// serveEdit saves an edited entry.
func (s *Server) serveEdit(w http.ResponseWriter, r *http.Request) {
	userID := s.user(r)
	if userID == "" {
		jsonError(w, http.StatusUnauthorized, "Your sign-in has expired. Ask the bot for a new link.")
		return
	}
	var e store.Entry
	if err := json.NewDecoder(r.Body).Decode(&e); err != nil {
		jsonError(w, http.StatusBadRequest, "invalid request")
		return
	}
	if err := cleanEdit(&e); err != nil {
		jsonError(w, http.StatusBadRequest, err.Error())
		return
	}
	if !s.editor.WebCanEdit(r.Context(), userID) {
		s.log.Warn().Str("user", userID).Str("repo", e.RepoURL).Msg("Refused web edit by a non-moderator")
		jsonError(w, http.StatusForbidden, "Only moderators of the log room can edit entries.")
		return
	}
	before, err := s.store.Edit(r.Context(), e, userID)
	if errors.Is(err, store.ErrNotFound) {
		jsonError(w, http.StatusNotFound, "That repository isn't in the list (anymore).")
		return
	} else if err != nil {
		s.log.Err(err).Str("repo", e.RepoURL).Msg("Failed to save web edit")
		jsonError(w, http.StatusInternalServerError, "database error, nothing was changed")
		return
	}
	after, err := s.store.GetByRepo(r.Context(), e.RepoURL)
	if err != nil || after == nil {
		after = &e
	}
	s.log.Info().Str("user", userID).Str("repo", e.RepoURL).Msg("Edited entry on the web page")
	go s.editor.WebEdited(s.background(), userID, *before, *after)
	writeJSON(w, http.StatusOK, map[string]any{"entry": after})
}

// cleanEdit checks and tidies an edited entry: a known kind, one or more games
// with a title (toolkits: none) and a system, known platforms, bounded text.
func cleanEdit(e *store.Entry) error {
	e.Extra = strings.Trim(strings.ReplaceAll(e.Extra, "\r\n", "\n"), "\n")
	switch {
	case !slices.Contains(store.Kinds, e.Kind):
		return errors.New("unknown type")
	case len(e.Games) == 0:
		return errors.New("add at least one game")
	case len(e.Games) > maxGames:
		return errors.New("too many games")
	case utf8.RuneCountInString(e.Extra) > store.MaxExtraLen:
		return errors.New("the extra info is too long")
	case !utf8.ValidString(e.Extra):
		return errors.New("invalid text")
	}
	for i := range e.Games {
		g := &e.Games[i]
		g.Game, g.OriginalSystem = oneLine(g.Game), oneLine(g.OriginalSystem)
		if e.Kind == store.KindToolkit {
			g.Game = ""
		} else if g.Game == "" {
			return errors.New("every game needs a title")
		}
		switch {
		case g.OriginalSystem == "":
			return errors.New("every game needs an original system")
		case utf8.RuneCountInString(g.Game) > maxTitleLen || utf8.RuneCountInString(g.OriginalSystem) > maxSystemLen:
			return errors.New("a title or system is too long")
		case !utf8.ValidString(g.Game) || !utf8.ValidString(g.OriginalSystem):
			return errors.New("invalid text")
		}
	}
	if len(e.OSes) == 0 {
		return errors.New("pick at least one platform")
	}
	for _, os := range e.OSes {
		if !oses.IsCanonical(os) {
			return errors.New("unknown platform " + os)
		}
	}
	e.Detected, e.GamesOnly, e.OtherGames = false, false, nil
	return nil
}

// oneLine trims s and collapses its whitespace, line breaks included.
func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }
