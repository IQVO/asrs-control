//go:build integration

package postgres_test

import (
	"context"
	"testing"

	"github.com/IQVO/asrs-control/internal/adapters/outbound/postgres"
	"github.com/IQVO/asrs-control/internal/domain/layout"
	"github.com/IQVO/asrs-control/internal/domain/storagemap"
	"github.com/IQVO/asrs-control/internal/testing/pgtest"
)

func TestStorageMapPersistsAndReleasesAPositionBlock(t *testing.T) {
	ctx := context.Background()
	pool := pgtest.Pool(t)
	maps := postgres.NewStorageMapRepo(pool)
	if err := maps.Ensure(ctx, tiny()); err != nil {
		t.Fatal(err)
	}
	m, err := maps.Get(ctx, tiny(), 2)
	if err != nil {
		t.Fatal(err)
	}
	p := layout.Position{Aisle: 2, Level: 1, Slot: 2, Depth: 1}
	want := storagemap.Block{ID: "blk-1", StorageJobID: "sj-9", Reason: "POSITION_OCCUPIED", BlockedAt: t0}
	if !m.Block(p, want) {
		t.Fatal("Block refused")
	}
	if err := maps.Save(ctx, "ASRS1", m); err != nil {
		t.Fatal(err)
	}
	got, err := maps.Get(ctx, tiny(), 2)
	if err != nil {
		t.Fatalf("a map with a block does not rehydrate: %v", err)
	}
	bs := got.Blocks()
	if len(bs) != 1 || bs[0].ID != want.ID || bs[0].StorageJobID != want.StorageJobID || bs[0].Reason != want.Reason ||
		!bs[0].BlockedAt.Equal(t0) || !got.Blocked(p) || got.Free() != 2 { // a blocked front takes its empty back too
		t.Fatalf("block lost: %+v (free %d)", bs, got.Free())
	}
	if _, err := got.Release("blk-1"); err != nil {
		t.Fatal(err)
	}
	if err := maps.Save(ctx, "ASRS1", got); err != nil {
		t.Fatal(err)
	}
	again, err := maps.Get(ctx, tiny(), 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(again.Blocks()) != 0 || again.Blocked(p) || again.Free() != 4 {
		t.Fatalf("the release was not persisted: %+v", again.Blocks())
	}
	if other, _ := maps.Get(ctx, tiny(), 1); len(other.Blocks()) != 0 {
		t.Fatal("a block leaked into another aisle")
	}
}
