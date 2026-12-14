package bootstrap

import (
	"github.com/goravel/framework/contracts/event"

	"goravel/app/events"
	"goravel/app/listeners"
)

// EventListeners returns the listeners bound to the app's events at boot.
// WithEventListeners registers each entry through the event module's Listen flow.
func EventListeners() []event.Entry {
	// One instance for both events: the event module rejects a second queueable
	// listener that reports an already claimed signature.
	shipment := listeners.NewSendShipmentNotification()

	return []event.Entry{
		event.On(events.NewOrderShipped(), shipment),
		event.On(events.NewOrderCanceled(), shipment),
	}
}
