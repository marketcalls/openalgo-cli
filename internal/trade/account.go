package trade

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/marketcalls/openalgo-cli/internal/wire"
	"github.com/shopspring/decimal"
)

// Mode implements Gateway.
func (c *Client) Mode(ctx context.Context) (Mode, error) {
	var reply struct {
		Data struct {
			Mode wire.Text `json:"mode"`
		} `json:"data"`
	}
	if _, err := c.read(ctx, quickRead, "/analyzer", nil, &reply); err != nil {
		return ModeUnknown, err
	}
	// This reply always names the mode, so one that does not is not to be trusted.
	mode := ParseMode(string(reply.Data.Mode))
	if reply.Data.Mode == "" || mode == ModeUnknown {
		return ModeUnknown, errBadReply
	}
	return mode, nil
}

// Broker implements Gateway.
func (c *Client) Broker(ctx context.Context) (string, error) {
	var reply struct {
		Data struct {
			Broker wire.Text `json:"broker"`
		} `json:"data"`
	}
	if _, err := c.read(ctx, quickRead, "/ping", nil, &reply); err != nil {
		return "", err
	}
	if reply.Data.Broker == "" {
		return "", errBadReply
	}
	return wire.Line(string(reply.Data.Broker)), nil
}

// rows is a reply whose data is decoded later.
type rows struct {
	Data json.RawMessage `json:"data"`
}

// Positions implements Gateway.
func (c *Client) Positions(ctx context.Context) PositionBook {
	book := PositionBook{SentAt: time.Now()}
	var reply rows
	got, err := c.read(ctx, quickRead, "/positionbook", nil, &reply)
	book.Mode, book.At = got.mode, got.at
	if err == nil {
		book.Rows, err = list(reply.Data, parsePosition)
	}
	book.Err = err
	return book
}

func parsePosition(data json.RawMessage) (Position, error) {
	var row struct {
		Symbol       wire.Text   `json:"symbol"`
		Exchange     wire.Text   `json:"exchange"`
		Product      wire.Text   `json:"product"`
		Quantity     wire.Number `json:"quantity"`
		AveragePrice wire.Number `json:"average_price"`
		LastPrice    wire.Number `json:"ltp"`
		PnL          wire.Number `json:"pnl"`
		LotSize      wire.Number `json:"lot_size"`
	}
	if err := wire.Decode(data, &row); err != nil {
		return Position{}, err
	}
	return Position{
		Ref:          market.Ref{Exchange: string(row.Exchange), Symbol: string(row.Symbol)},
		Product:      market.Product(strings.ToUpper(string(row.Product))),
		Quantity:     row.Quantity.NullDecimal,
		AveragePrice: row.AveragePrice.Positive(),
		LastPrice:    row.LastPrice.Positive(),
		PnL:          row.PnL.NullDecimal,
		Multiplier:   row.LotSize.Positive(),
	}, nil
}

// OrderStatus implements Gateway.
func (c *Client) OrderStatus(ctx context.Context, orderID string) OrderRead {
	var reply rows
	body := map[string]any{"strategy": c.strategy, "orderid": orderID}
	got, err := c.read(ctx, quickRead, "/orderstatus", body, &reply)
	read := OrderRead{Mode: got.mode, At: got.at}
	if FailureOf(err) == FailureNotFound && got.message == "Order "+orderID+" not found" {
		read.Reading = NotReported
		if read.Mode == ModeUnknown {
			read.Mode = ModeLive // the sandbox always names itself here
		}
		return read
	}
	if err == nil {
		read.Order, err = ParseOrder(reply.Data)
	}
	if err == nil && read.Order.ID != orderID {
		read.Order, err = Order{}, errBadReply
	}
	if err != nil {
		read.Err = err
		return read
	}
	read.Reading = Reported
	return read
}

// OrderBook implements Gateway.
func (c *Client) OrderBook(ctx context.Context) OrderBook {
	var reply struct {
		Data struct {
			Orders json.RawMessage `json:"orders"`
		} `json:"data"`
	}
	got, err := c.read(ctx, heavyRead, "/orderbook", nil, &reply)
	book := OrderBook{Mode: got.mode, At: got.at}
	if err == nil {
		book.Orders, err = list(reply.Data.Orders, ParseOrder)
	}
	book.Orders = slices.DeleteFunc(book.Orders, Order.blank)
	book.Err = err
	book.Blank = err == nil && len(book.Orders) == 0 && string(reply.Data.Orders) != "[]"
	return book
}

// TradeBook implements Gateway.
func (c *Client) TradeBook(ctx context.Context) TradeBook {
	var reply rows
	got, err := c.read(ctx, heavyRead, "/tradebook", nil, &reply)
	book := TradeBook{Mode: got.mode, At: got.at}
	if err == nil {
		book.Trades, err = list(reply.Data, parseTrade)
	}
	book.Err = err
	return book
}

func parseTrade(data json.RawMessage) (Trade, error) {
	var row struct {
		orderFields
		TradePrice wire.Number `json:"average_price"`
	}
	if err := wire.Decode(data, &row); err != nil {
		return Trade{}, err
	}
	if row.OrderID == "" {
		return Trade{}, errBadReply // the sum of an order's trades would be wrong without it
	}
	return Trade{
		OrderID:  string(row.OrderID),
		Ref:      row.ref(),
		Product:  row.product(),
		Side:     ParseSide(string(row.Action)),
		Quantity: row.Quantity.Positive(),
		Price:    row.TradePrice.Positive(),
	}, nil
}

// orderFields are the fields that rows of orders and trades share.
type orderFields struct {
	OrderID  wire.Text   `json:"orderid"`
	Symbol   wire.Text   `json:"symbol"`
	Exchange wire.Text   `json:"exchange"`
	Product  wire.Text   `json:"product"`
	Action   wire.Text   `json:"action"`
	Quantity wire.Number `json:"quantity"`
}

func (f orderFields) ref() market.Ref {
	return market.Ref{Exchange: string(f.Exchange), Symbol: string(f.Symbol)}
}

func (f orderFields) product() market.Product {
	return market.Product(strings.ToUpper(string(f.Product)))
}

// blank reports whether a row names neither an order nor a contract. The server makes
// one such row of an order book that its broker did not send, so it says nothing, and
// least of all that there is an order.
func (o Order) blank() bool { return o.ID == "" && o.Symbol == "" }

// ParseOrder reads one order as the server writes it in the order book, in the
// answer to a status call and in an order update. Fields that are missing or
// cannot be read are left at their zero value. The error is a *ReadError.
func ParseOrder(data json.RawMessage) (Order, error) {
	var row struct {
		orderFields
		PriceType       wire.Text   `json:"pricetype"`
		StatusPriceType wire.Text   `json:"price_type"` // in the sandbox's answer to a status call
		Status          wire.Text   `json:"order_status"`
		Filled          wire.Number `json:"filled_quantity"`
		AveragePrice    wire.Number `json:"average_price"`
		Price           wire.Number `json:"price"`
		TriggerPrice    wire.Number `json:"trigger_price"`
		RejectionReason wire.Text   `json:"rejection_reason"`
	}
	if wire.Decode(data, &row) != nil {
		return Order{}, errBadReply
	}
	order := Order{
		ID:           string(row.OrderID),
		Ref:          row.ref(),
		Product:      row.product(),
		Side:         ParseSide(string(row.Action)),
		PriceType:    parsePriceType(string(cmp.Or(row.PriceType, row.StatusPriceType))),
		Status:       ParseOrderStatus(string(row.Status)),
		StatusText:   wire.Line(string(row.Status)),
		Quantity:     row.Quantity.Positive(),
		Filled:       row.Filled.NullDecimal,
		AveragePrice: row.AveragePrice.Positive(),
		Limit:        row.Price.Positive(),
		Trigger:      row.TriggerPrice.Positive(),
		Reason:       wire.Line(string(row.RejectionReason)),
	}
	// Some brokers leave the filled quantity at 0 when they mean that they do not
	// report it, which a complete order proves.
	if order.Filled.Decimal.IsNegative() || order.Status == OrderComplete && order.Filled.Decimal.IsZero() {
		order.Filled = decimal.NullDecimal{}
	}
	return order, nil
}

func parsePriceType(text string) PriceType {
	switch t := PriceType(strings.ToUpper(text)); t {
	case PriceMarket, PriceLimit, PriceStopLimit, PriceStopMarket:
		return t
	}
	return ""
}
