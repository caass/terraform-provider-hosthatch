// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"errors"
	"fmt"
	"time"

	"go.swag.lgbt/terraform-provider-hosthatch/internal/hosthatch"
)

// waits are how long to wait for things HostHatch does in the background.
// Tests shorten them.
var waits = struct {
	poll time.Duration
	// payment is for an order to be paid from account credit. One that needs a
	// person isn't worth blocking on: the apply can't show the invoice's link
	// until it ends.
	payment time.Duration
	order   time.Duration
	action  time.Duration
	// shutdown is for a system to shut down before its power is cut.
	shutdown time.Duration
	// cancel is only for a prompt cancellation: HostHatch may also take longer
	// than is worth waiting for, and nothing depends on it.
	cancel time.Duration
}{
	poll:     5 * time.Second,
	payment:  time.Minute,
	order:    30 * time.Minute,
	action:   30 * time.Minute,
	shutdown: time.Minute,
	cancel:   time.Minute,
}

// poll calls check until it reports that it is done, or the timeout is over. It
// returns whether it was done.
func poll(ctx context.Context, timeout time.Duration, check func() (done bool, err error)) (bool, error) {
	deadline := time.Now().Add(timeout)
	for {
		done, err := check()
		if done || err != nil {
			return done, err
		}
		if time.Now().After(deadline) {
			return false, nil
		}
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-time.After(waits.poll):
		}
	}
}

// waitForOrder waits for an order to be final, or to need someone. It always
// returns the order as last seen.
func (d *providerData) waitForOrder(ctx context.Context, project string, order *hosthatch.Order) (*hosthatch.Order, error) {
	start := time.Now()
	_, err := poll(ctx, waits.order, func() (bool, error) {
		// Also when it was placed a moment ago: the first answer may only have
		// its id.
		current, err := d.client.GetOrder(ctx, project, order.ID)
		if err != nil {
			return false, err
		}
		order = current
		needsSomeone := order.Status == hosthatch.OrderAwaitingPayment || order.Status == hosthatch.OrderUnderReview
		return order.IsFinal() || needsSomeone && time.Since(start) > waits.payment, nil
	})
	return order, err
}

// describeOpenOrder says where an order stands, and what to do about it.
func describeOpenOrder(o *hosthatch.Order) string {
	switch o.Status {
	case hosthatch.OrderAwaitingPayment:
		text := fmt.Sprintf("Order %d is waiting for payment.", o.ID)
		if o.Invoice != nil {
			if o.Invoice.Total != nil {
				text += fmt.Sprintf(" The invoice is for %s %s.", *o.Invoice.Total, o.Invoice.Currency)
			}
			text += " The project's owner can pay it at " + o.Invoice.URL
		}
		return text
	case hosthatch.OrderUnderReview:
		return fmt.Sprintf("HostHatch is reviewing order %d, and replies in the ticket it opened for it.", o.ID)
	case "":
		return fmt.Sprintf("Order %d was placed, but its status isn't known.", o.ID)
	default:
		return fmt.Sprintf("Order %d is %s.", o.ID, o.Status)
	}
}

// waitForAction waits for an action to succeed.
func (d *providerData) waitForAction(ctx context.Context, project string, action *hosthatch.Action) error {
	done, err := poll(ctx, waits.action, func() (bool, error) {
		current, err := d.client.GetAction(ctx, project, action.ID)
		if err != nil {
			return false, err
		}
		action = current
		return action.Status == hosthatch.ActionSuccess || action.Status == hosthatch.ActionError, nil
	})
	switch {
	case err != nil:
		return fmt.Errorf("could not check on action %d: %w", action.ID, err)
	case !done:
		return fmt.Errorf("action %d is still %s after %s", action.ID, action.Status, waits.action)
	case action.Status == hosthatch.ActionError && action.Error != nil:
		return errors.New(action.Error.Message)
	case action.Status == hosthatch.ActionError:
		return fmt.Errorf("action %d failed", action.ID)
	}
	return nil
}

// restart shuts a server down, or cuts its power if that takes too long, and
// starts it again, which applies its pending changes. It leaves a server alone
// that is off already, and returns whether it restarted it.
func (d *providerData) restart(ctx context.Context, project, id string) (bool, error) {
	server, err := d.client.GetServer(ctx, project, id)
	if err != nil {
		return false, err
	}
	if server.Status == hosthatch.ServerStopped {
		return false, nil
	}

	// From here on, an interrupted apply must not leave the server off.
	ctx = context.WithoutCancel(ctx)
	action, err := d.client.ShutDownServer(ctx, project, id)
	if err != nil {
		return false, err
	}
	// If this fails, the power is cut below.
	_ = d.waitForAction(ctx, project, action)
	_, _ = poll(ctx, waits.shutdown, func() (bool, error) {
		server, err := d.client.GetServer(ctx, project, id)
		return err == nil && server.Status == hosthatch.ServerStopped, nil
	})
	offErr := d.powerOff(ctx, project, id)

	// Even if cutting the power failed: it may have been carried out.
	if action, err = d.client.PowerOnServer(ctx, project, id); err == nil {
		err = d.waitForAction(ctx, project, action)
	}
	if err != nil {
		return false, fmt.Errorf("it was shut down, and may still be off: %w", err)
	}
	if offErr != nil {
		return false, fmt.Errorf("it didn't shut down: %w", offErr)
	}
	return true, nil
}

// rebootHint is how to apply changes that need a reboot.
func rebootHint(server string) string {
	return fmt.Sprintf("Reboot %s in the HostHatch console or through its API. A reboot from inside the server isn't enough. "+
		"Set allow_reboot = true to have this done for you next time.", server)
}

// powerOff makes sure that a cancelled server is off. One that is gone is.
func (d *providerData) powerOff(ctx context.Context, project, id string) error {
	server, err := d.client.GetServer(ctx, project, id)
	if err == nil && server.Status != hosthatch.ServerStopped {
		var action *hosthatch.Action
		if action, err = d.client.PowerOffServer(ctx, project, id); err == nil {
			ctx, cancel := context.WithTimeout(ctx, waits.cancel)
			defer cancel()
			err = d.waitForAction(ctx, project, action)
		}
	}
	if hosthatch.IsCode(err, hosthatch.CodeNotFound) {
		return nil
	}
	return err
}

// waitForServerGone waits for a cancelled server to be deleted.
func (d *providerData) waitForServerGone(ctx context.Context, project, id string) (bool, error) {
	return poll(ctx, waits.cancel, func() (bool, error) {
		_, err := d.client.GetServer(ctx, project, id)
		if hosthatch.IsCode(err, hosthatch.CodeNotFound) {
			return true, d.confirmGone(ctx, project)
		}
		return false, err
	})
}
