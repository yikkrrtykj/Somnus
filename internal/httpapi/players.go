package httpapi

import (
	"github.com/yikkrrtykj/monitor-autoconfig/internal/apperr"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/auth"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/players"
)

// PlayersView is what the API reads from the players runtime (published
// views only).
type PlayersView interface {
	Get(ws string) (*players.Published, bool)
	Enabled(ws string) bool
}

func playerRoutes(s *Server) []Route {
	return []Route{
		{Method: "GET", Path: "/api/v2/workspaces/{ws}/projections/tournament/trend", Scope: ScopeWorkspace, Action: auth.ActionProjectionRead, Open: true, Handler: s.tournamentTrend},
		{Method: "GET", Path: "/api/v2/workspaces/{ws}/projections/event/trend", Scope: ScopeWorkspace, Action: auth.ActionProjectionRead, Open: true, Handler: s.eventTrend},
	}
}

func (s *Server) playersPublished(rc *requestContext) (*players.Published, error) {
	if s.deps.Players == nil || !s.deps.Players.Enabled(rc.ws) {
		return nil, apperr.New(apperr.CodeUnavailable, "player monitoring is not enabled")
	}
	p, ok := s.deps.Players.Get(rc.ws)
	if !ok {
		return nil, apperr.New(apperr.CodeUnavailable, "players view not yet available")
	}
	return p, nil
}
