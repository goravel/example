package events

import "github.com/goravel/framework/contracts/event"

type OrderCanceled struct {
	OrderID string
}

func NewOrderCanceled(orderID string) *OrderCanceled {
	return &OrderCanceled{OrderID: orderID}
}

func (receiver *OrderCanceled) Handle(args []event.Arg) ([]event.Arg, error) {
	return args, nil
}
