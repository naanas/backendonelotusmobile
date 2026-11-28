// Package catalog: data referensi (area tubuh, layanan, cabang & ruang, template) untuk staf (OW-11/12/17).
package catalog

import (
	"context"

	"github.com/onelotuspt/api/internal/app"
	"github.com/onelotuspt/api/internal/db"
	"github.com/onelotuspt/api/internal/platform/principal"
)

type Service struct{ d *app.Deps }

func New(d *app.Deps) *Service { return &Service{d: d} }

// ---- cabang ----

type Branch struct {
	db.Branch
	Rooms []db.Room
}

func (s *Service) Branches(ctx context.Context) ([]Branch, error) {
	p := principal.From(ctx)
	rows, err := s.d.Q.ListBranchesFor(ctx, p.BranchIDs)
	if err != nil {
		return nil, err
	}
	rooms, err := s.d.Q.ListAllRooms(ctx, p.BranchIDs)
	if err != nil {
		return nil, err
	}
	out := make([]Branch, len(rows))
	for i, b := range rows {
		out[i] = Branch{Branch: b, Rooms: []db.Room{}}
		for _, r := range rooms {
			if r.BranchID == b.ID {
				out[i].Rooms = append(out[i].Rooms, r)
			}
		}
	}
	return out, nil
}

// ---- template ----
