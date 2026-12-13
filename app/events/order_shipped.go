package events

import "github.com/goravel/framework/contracts/event"

type OrderShipped struct {
	OrderID string
}

func NewOrderShipped(orderID string) *OrderShipped {
	return &OrderShipped{OrderID: orderID}
}

func (receiver *OrderShipped) Handle(args []event.Arg) ([]event.Arg, error) {
	return args, nil
}
