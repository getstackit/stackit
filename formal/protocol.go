package main

import (
	"fmt"

	"github.com/getstackit/stackit/formal/internal/replay"
)

// A mutation must fail for the intended reason, at a sequence of operations
// that the corresponding Go fixture can actually reproduce.
type mutation struct {
	fault, invariant, schedule, fixture string
}

func (c checker) protocol(model, pkg string, mutations []mutation, extra ...string) error {
	for _, violation := range []string{"", witness} {
		if _, err := c.run(check{model: model, fault: noFault, violation: violation}); err != nil {
			return err
		}
	}
	cases := extra
	for _, m := range mutations {
		trace, err := c.run(check{model: model, fault: m.fault, violation: m.invariant})
		if err != nil {
			return err
		}
		schedule, _, err := replay.Schedule(trace)
		if err != nil {
			return err
		}
		if schedule != m.schedule {
			return fmt.Errorf("%s %s: %s cannot replay %q (expected %q)", model, m.fault, m.fixture, schedule, m.schedule)
		}
		cases = append(cases, m.fixture)
	}
	_, err := replay.Run(pkg, cases)
	return err
}

func (c checker) reservation() error {
	const overlap = "Plan -> PlanPrefix -> PushPrefix -> Push"
	const compete = "TestExternalCompetingReservations"
	return c.protocol("Reservation", "./internal/actions/merge", []mutation{
		{"noLease", "Exclusive", overlap, compete},
		{"split", "Complete", overlap, compete},
		{"reopen", "Retired", "Plan -> Push -> Interrupt -> Abort -> Retry -> SyncLocal -> Create", "TestExternalLostPushReply/abort"},
		{"duplicate", "OnePR", "Plan -> Push -> SyncLocal -> Create -> Interrupt -> Retry -> SyncLocal -> Create", "TestExternalPrepare"},
		{"stale", "Prepared", "Plan -> Push -> SyncLocal -> Create -> Change -> Bind -> Verify", "TestExternalRechecksAfterPublication"},
	}, "TestExternalLostPushReply/retry")
}
