package sqlite

import (
	"context"
	"errors"
	"testing"
	"time"

	"relayhub/internal/model"
	"relayhub/internal/store"
)

func TestWithTxRollbackAndNestedMethods(t *testing.T) {
	st := testStore(t)
	ctx := context.Background()
	site := testSite(t, st, "atomic")
	failure := errors.New("second step failed")
	err := st.WithTx(ctx, func(tx store.Store) error {
		if err := tx.UpdateSiteAfterLogin(ctx, site.ID, "newapi", "new name", "", 1); err != nil {
			return err
		}
		if err := tx.InsertSnapshot(ctx, &model.Snapshot{SiteID: site.ID, TS: NowISO()}); err != nil {
			return err
		}
		return failure
	})
	if !errors.Is(err, failure) {
		t.Fatal(err)
	}
	got, err := st.GetSite(ctx, site.ID)
	if err != nil {
		t.Fatal(err)
	}
	snap, err := st.LatestSnapshot(ctx, site.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "" || got.LastLoginAt != "" || snap != nil {
		t.Fatal("partial login persisted")
	}
	records := []model.UsageRecord{{ExtID: "atomic", Day: "2026-12-09", Cost: 2}}
	err = st.WithTx(ctx, func(tx store.Store) error {
		if _, err := tx.InsertUsage(ctx, site.ID, records); err != nil {
			return err
		}
		if err := tx.SaveLogCursor(ctx, &model.LogCursor{SiteID: site.ID, WatermarkTS: 123}); err != nil {
			return err
		}
		if _, err := tx.StartSyncRun(ctx, "sync", &site.ID); err != nil {
			return err
		}
		return failure
	})
	if !errors.Is(err, failure) {
		t.Fatal(err)
	}
	counts, err := st.DebugCounts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	total, err := st.SumCost(ctx, "2026-12-09", "2026-12-09")
	if err != nil {
		t.Fatal(err)
	}
	cursor, err := st.GetLogCursor(ctx, site.ID)
	if err != nil {
		t.Fatal(err)
	}
	if counts["usage_records"] != 0 || counts["sync_runs"] != 0 || total != 0 || cursor.WatermarkTS != 0 {
		t.Fatal("partial batch persisted")
	}
	if err := st.WithTx(ctx, func(tx store.Store) error {
		if _, err := tx.InsertUsage(ctx, site.ID, records); err != nil {
			return err
		}
		return tx.WithTx(ctx, func(inner store.Store) error { return inner.SetKV(ctx, "nested", "committed") })
	}); err != nil {
		t.Fatal(err)
	}
	if got, ok := st.GetKV(ctx, "nested"); !ok || got != "committed" {
		t.Fatal("nested transaction lost")
	}
}

func TestWithTxPanicRollback(t *testing.T) {
	st := testStore(t)
	ctx := context.Background()
	func() {
		defer func() {
			if recover() == nil {
				t.Error("panic swallowed")
			}
		}()
		_ = st.WithTx(ctx, func(tx store.Store) error {
			if err := tx.SetKV(ctx, "panic", "dirty"); err != nil {
				t.Fatal(err)
			}
			panic("boom")
		})
	}()
	if _, ok := st.GetKV(ctx, "panic"); ok {
		t.Fatal("panic committed")
	}
}

func TestNotificationDeliveryFailureRollsBackEvent(t *testing.T) {
	st := testStore(t)
	ctx := context.Background()
	now := time.Now()
	if _, err := st.db.ExecContext(ctx, `INSERT INTO user_notify_binding(user_id,channel,address,verified_at,created_at) VALUES(1,'email','a@example.com',1,1); CREATE TRIGGER refuse_delivery BEFORE INSERT ON notify_delivery BEGIN SELECT RAISE(ABORT,'blocked'); END`); err != nil {
		t.Fatal(err)
	}
	cfg := model.DefaultSettings()
	cfg.SMTPEnabled = true
	cfg.NotifyDailyLimit = 100
	n := model.Notification{UserID: 1}
	n.Event.Day = "2026-12-09"
	n.Event.Level = "warning"
	n.Event.Category = "quota"
	if _, err := st.ReserveNotification(ctx, n, cfg, now); err == nil {
		t.Fatal("expected delivery failure")
	}
	var count int
	if err := st.db.QueryRowContext(ctx, `SELECT count(*) FROM notify_event`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatal("event survived failed delivery")
	}
}
