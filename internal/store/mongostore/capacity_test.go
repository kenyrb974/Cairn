package mongostore

import (
	"context"
	"testing"
	"time"

	"github.com/kenyrb974/cairn/internal/capacity"
)

func testRoomMarks(t *testing.T, ctx context.Context, s *Store) {
	t.Helper()
	at := time.Date(2026, 12, 22, 3, 4, 5, 0, time.UTC)
	for _, m := range []capacity.Mark{
		{Week: "2026-12-21", Node: "p:x:1", TakenAt: at, Room: capacity.Room{Memory: 1}},
		{Week: "2026-12-14", Node: "p:x:1", TakenAt: at},
		{Week: "2026-12-21", Node: "p:x:1", TakenAt: at, Room: capacity.Room{Memory: 2, MemoryLimit: 3, Disk: 4, DiskLimit: 5}},
	} {
		if err := s.SaveRoomMark(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.RoomMarks(ctx, "2026-12-01")
	if err != nil || len(got) != 2 || got[0].Week != "2026-12-14" || got[1].Room != (capacity.Room{Memory: 2, MemoryLimit: 3, Disk: 4, DiskLimit: 5}) {
		t.Fatalf("room marks = %+v, %v", got, err)
	}
	if got, _ := s.RoomMarks(ctx, "2026-12-15"); len(got) != 1 {
		t.Errorf("since: %+v", got)
	}
}
