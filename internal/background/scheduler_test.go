package background_test

import (
	"context"
	"testing"
	"time"

	"arcticexpress/internal/background"
	"arcticexpress/internal/domain"
	"arcticexpress/internal/service"
	"arcticexpress/internal/store"
)

// shutdownBudget bounds how long a scheduler shutdown may take in tests.
const shutdownBudget = 5 * time.Second

type rig struct {
	clock    *domain.FixedClock
	store    *store.Store
	booking  *service.BookingService
	shipping *service.ShippingService
}

func newRig() *rig {
	clock := domain.NewFixedClock(time.Date(2026, 6, 1, 8, 0, 0, 0, time.UTC))
	st := store.New(clock)
	return &rig{
		clock:    clock,
		store:    st,
		booking:  service.NewBookingService(st),
		shipping: service.NewShippingService(st),
	}
}

func (r *rig) scheduler(interval time.Duration) *background.Scheduler {
	return background.NewScheduler(r.booking, r.shipping, r.store, interval)
}

// stopWithin runs Stop and fails the test if it does not return in time.
func stopWithin(t *testing.T, s *background.Scheduler, what string) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		s.Stop()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(shutdownBudget):
		t.Fatalf("%s did not complete within %s", what, shutdownBudget)
	}
}

// TestSchedulerStopCompletes asserts a started scheduler can be shut down.
func TestSchedulerStopCompletes(t *testing.T) {
	r := newRig()
	s := r.scheduler(50 * time.Millisecond)
	s.Start()
	time.Sleep(20 * time.Millisecond)
	stopWithin(t, s, "Stop after Start")
}

// TestSchedulerStopCompletesAfterSeveralTicks asserts shutdown still completes
// once the loop has been running for a while.
func TestSchedulerStopCompletesAfterSeveralTicks(t *testing.T) {
	r := newRig()
	s := r.scheduler(10 * time.Millisecond)
	s.Start()
	time.Sleep(80 * time.Millisecond)
	stopWithin(t, s, "Stop after several ticks")
}

// TestSchedulerStopCompletesWithLongInterval asserts shutdown does not wait for
// the next tick.
func TestSchedulerStopCompletesWithLongInterval(t *testing.T) {
	r := newRig()
	s := r.scheduler(10 * time.Minute)
	s.Start()
	time.Sleep(20 * time.Millisecond)
	stopWithin(t, s, "Stop with a long tick interval")
}

// TestSchedulerStopIsIdempotent asserts a second shutdown request is harmless.
func TestSchedulerStopIsIdempotent(t *testing.T) {
	r := newRig()
	s := r.scheduler(50 * time.Millisecond)
	s.Start()
	time.Sleep(20 * time.Millisecond)
	stopWithin(t, s, "first Stop")
	stopWithin(t, s, "second Stop")
}

// TestSchedulerStopWithoutStart asserts shutting down a scheduler that was never
// started returns immediately.
func TestSchedulerStopWithoutStart(t *testing.T) {
	r := newRig()
	s := r.scheduler(50 * time.Millisecond)
	stopWithin(t, s, "Stop without Start")
}

// TestSchedulerReleasesExpiredDepositsOnTick keeps the scheduler's actual job
// covered: an expired deposit lock is released and the waitlist is promoted.
func TestSchedulerReleasesExpiredDepositsOnTick(t *testing.T) {
	r := newRig()
	ctx := context.Background()

	first, err := domain.NewCustomer("cust_first", "First", domain.CustomerTypeFreightForwarder, 5, "am_1")
	if err != nil {
		t.Fatalf("customer: %v", err)
	}
	queued, err := domain.NewCustomer("cust_queued", "Queued", domain.CustomerTypeFreightForwarder, 9, "am_1")
	if err != nil {
		t.Fatalf("customer: %v", err)
	}
	if err := r.store.CreateCustomer(ctx, first); err != nil {
		t.Fatalf("create customer: %v", err)
	}
	if err := r.store.CreateCustomer(ctx, queued); err != nil {
		t.Fatalf("create customer: %v", err)
	}

	atd := r.clock.Now().Add(480 * time.Hour)
	voyage, err := domain.NewVoyage("vy1", "MV Arctic", "CNSHA", []domain.PortCall{
		{PortCode: "CNSHA", Sequence: 1, ETA: atd},
		{PortCode: "NLRTM", Sequence: 2, ETA: atd.Add(48 * time.Hour)},
		{PortCode: "DEHAM", Sequence: 3, ETA: atd.Add(72 * time.Hour)},
	}, 20, 100.0, atd)
	if err != nil {
		t.Fatalf("voyage: %v", err)
	}
	if err := r.store.CreateVoyage(ctx, voyage); err != nil {
		t.Fatalf("create voyage: %v", err)
	}

	submit := func(key, customerID string) string {
		t.Helper()
		batch, err := domain.NewCargoBatch("batch_"+key, domain.CargoTypeEnergyStorage, 1000, 20, -10, 25)
		if err != nil {
			t.Fatalf("batch: %v", err)
		}
		b, err := r.booking.SubmitBooking(ctx, service.SubmitBookingRequest{
			IdempotencyKey:  key,
			CustomerID:      customerID,
			VoyageID:        "vy1",
			OriginPort:      "CNSHA",
			DestinationPort: "NLRTM",
			CargoBatches:    []domain.CargoBatch{*batch},
			Documents: []domain.Document{
				{ID: "d1_" + key, Type: domain.DocTypeCustomsDeclaration, Status: domain.DocStatusMissing},
				{ID: "d2_" + key, Type: domain.DocTypeBillOfLading, Status: domain.DocStatusMissing},
			},
		})
		if err != nil {
			t.Fatalf("submit %s: %v", key, err)
		}
		if _, err := r.booking.AllocateVoyage(ctx, "vy1"); err != nil {
			t.Fatalf("allocate %s: %v", key, err)
		}
		return b.ID
	}

	firstID := submit("first", "cust_first")
	queuedID := submit("queued", "cust_queued")

	r.clock.Advance(5 * time.Hour)
	s := r.scheduler(10 * time.Minute)
	s.Tick(ctx)

	releasedBooking, err := r.booking.GetBooking(ctx, firstID)
	if err != nil {
		t.Fatalf("get first: %v", err)
	}
	if releasedBooking.Status != domain.StatusReleased {
		t.Fatalf("expected the expired lock released, got %s", releasedBooking.Status)
	}
	promoted, err := r.booking.GetBooking(ctx, queuedID)
	if err != nil {
		t.Fatalf("get queued: %v", err)
	}
	if promoted.Status != domain.StatusSpaceLocked {
		t.Fatalf("expected the queued booking promoted, got %s", promoted.Status)
	}
}

// TestSchedulerStopCompletesAfterTickWork asserts shutdown works on a scheduler
// that has actually done work.
func TestSchedulerStopCompletesAfterTickWork(t *testing.T) {
	r := newRig()
	s := r.scheduler(10 * time.Millisecond)
	s.Start()
	time.Sleep(50 * time.Millisecond)
	s.Tick(context.Background())
	stopWithin(t, s, "Stop after tick work")
}
