package bootstrap

import (
	"github.com/goravel/framework/contracts/event"

	"goravel/app/events"
	"goravel/app/listeners"
)

// EventListeners returns the listeners bound to the app's events at boot.
// WithEventListeners registers them through the event module's Listen flow.
func EventListeners() []event.Registration {
	return []event.Registration{
		event.On(event.Of(events.NewOrderShipped()), listeners.NewSendShipmentNotification()),
		event.On(event.Of(events.NewOrderCanceled()), listeners.NewSendShipmentNotification()),
	}
}
