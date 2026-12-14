package listeners

import (
	"github.com/goravel/framework/contracts/event"

	"goravel/app/events"
)

var TestResultOfSendShipmentNotification []string

type SendShipmentNotification struct {
}

func NewSendShipmentNotification() *SendShipmentNotification {
	return &SendShipmentNotification{}
}

func (receiver *SendShipmentNotification) Signature() string {
	return "send_shipment_notification"
}

func (receiver *SendShipmentNotification) Queue(args ...any) event.Queue {
	return event.Queue{
		Enable:     true,
		Connection: "",
		Queue:      "",
	}
}

func (receiver *SendShipmentNotification) Handle(evt any, args ...any) error {
	// A value entry delivers the event itself, as a JSON copy through the queue,
	// so only its exported fields arrive. A name entry delivers the name instead.
	switch order := evt.(type) {
	case *events.OrderShipped:
		TestResultOfSendShipmentNotification = append(TestResultOfSendShipmentNotification, order.OrderID)
	case *events.OrderCanceled:
		TestResultOfSendShipmentNotification = append(TestResultOfSendShipmentNotification, order.OrderID)
	}

	return nil
}
