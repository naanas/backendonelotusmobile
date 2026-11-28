package http

import (
	"context"
	"encoding/json"
	"time"

	"github.com/google/uuid"
	"github.com/onelotuspt/api/internal/db"
	"github.com/onelotuspt/api/internal/http/api"
	"github.com/onelotuspt/api/internal/platform/page"
	"github.com/onelotuspt/api/internal/platform/principal"
)

func pageInfo(i page.Info) api.PageInfo {
	return api.PageInfo{NextCursor: i.NextCursor, HasMore: i.HasMore}
}

func jsonMap(raw []byte) *map[string]any {
	m := map[string]any{}
	_ = json.Unmarshal(raw, &m)
	return &m
}

// ---- Staf (OW-08) ----

// ---- Persetujuan (OW-06) ----

// ---- Notifikasi (UM-09, UM-13) ----

func subject(ctx context.Context) (db.SubjectType, uuid.UUID) {
	p := principal.From(ctx)
	return db.SubjectType(p.Type), p.ID
}

func (s *Server) GetNotifications(ctx context.Context, req api.GetNotificationsRequestObject) (api.GetNotificationsResponseObject, error) {
	kind, id := subject(ctx)
	c, err := page.Decode(req.Params.Cursor)
	if err != nil {
		return nil, err
	}
	limit := page.Limit(req.Params.Limit)
	rows, err := s.d.Q.ListNotifications(ctx, db.ListNotificationsParams{RecipientType: kind, RecipientID: id,
		UnreadOnly: deref(req.Params.UnreadOnly), BeforeAt: c.At, BeforeID: c.ID, Lim: int32(limit + 1)})
	if err != nil {
		return nil, err
	}
	rows, info := page.Trim(rows, limit, func(n db.Notification) (time.Time, uuid.UUID) { return n.CreatedAt, n.ID })
	out := make([]api.Notification, len(rows))
	for i, n := range rows {
		out[i] = api.Notification{Id: n.ID, Type: n.Type, Title: n.Title, Body: ptr(n.Body), DeepLink: n.DeepLink,
			Data: jsonMap(n.Data), ReadAt: n.ReadAt, CreatedAt: n.CreatedAt}
	}
	return api.GetNotifications200JSONResponse{Data: out, Page: pageInfo(info)}, nil
}

func (s *Server) PostNotificationsReadAll(ctx context.Context, _ api.PostNotificationsReadAllRequestObject) (api.PostNotificationsReadAllResponseObject, error) {
	kind, id := subject(ctx)
	if err := s.d.Q.MarkAllNotificationsRead(ctx, db.MarkAllNotificationsReadParams{RecipientType: kind, RecipientID: id}); err != nil {
		return nil, err
	}
	return api.PostNotificationsReadAll204Response{}, nil
}
