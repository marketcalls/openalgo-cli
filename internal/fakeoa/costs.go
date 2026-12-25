package fakeoa

import (
	"fmt"
	"net/http"
	"slices"

	"github.com/marketcalls/openalgo-cli/internal/market"
	"github.com/shopspring/decimal"
)

func init() {
	above := func(what string) func(decimal.Decimal) string {
		return func(d decimal.Decimal) string {
			if !d.IsPositive() {
				return what + " must be a positive number."
			}
			return ""
		}
	}
	addCall("/margin", required("positions"), (*Server).marginReply)
	addCall("/charges", append(required("symbol", "exchange"),
		field{name: "action", required: true, allowed: []string{"BUY", "SELL", "buy", "sell"}},
		field{name: "product", required: true, allowed: []string{"MIS", "NRML", "CNC"}},
		field{name: "quantity", required: true, number: true, check: above("Quantity")},
		field{name: "price", required: true, number: true, check: above("Price")},
	), (*Server).chargesReply)
}

// marginReply asks for a fifth of the value. The real server asks the live broker
// in sandbox mode too, and its answer names no mode.
func (s *Server) marginReply(body object) reply {
	legs, _ := body["positions"].([]any)
	if len(legs) < 1 || len(legs) > 50 {
		return failure(http.StatusBadRequest, "{'positions': ['Positions must contain 1 to 50 items.']}")
	}
	position := append(required("symbol", "exchange", "quantity"),
		field{name: "action", required: true, allowed: []string{"BUY", "SELL", "buy", "sell"}},
		field{name: "product", required: true, allowed: []string{"MIS", "NRML", "CNC"}},
		field{name: "pricetype", required: true, allowed: []string{"MARKET", "LIMIT", "SL", "SL-M"}},
		field{name: "price"}, field{name: "trigger_price"})
	total := decimal.Zero
	for i, entry := range legs {
		leg, _ := entry.(object)
		if problem := position.check(leg); problem != "" {
			return failure(http.StatusBadRequest, fmt.Sprintf("{'positions': {%d: %s}}", i, problem))
		}
		// The server takes numbers as texts here, and whole quantities only.
		quantity, err := decimal.NewFromString(text(leg, "quantity"))
		if err != nil || !quantity.IsInteger() || !quantity.IsPositive() {
			return failure(http.StatusBadRequest, fmt.Sprintf("Position %d: Quantity must be a positive number", i+1))
		}
		price, _ := decimal.NewFromString(text(leg, "price"))
		if !price.IsPositive() {
			price = s.prices[refOf(leg)].Last
		}
		total = total.Add(quantity.Mul(price))
	}
	total = total.Mul(decimal.RequireFromString("0.2")).Round(2)
	exposure := total.Mul(decimal.RequireFromString("0.3")).Round(2)
	return success(object{"data": object{
		"total_margin_required": num(total), "span_margin": num(total.Sub(exposure)), "exposure_margin": num(exposure),
	}})
}

// chargesReply makes up an estimate. Its shape is that of the real one, which is
// worked out from a plan and not asked from the broker.
func (s *Server) chargesReply(body object) reply {
	ref := refOf(body)
	if _, known := s.contract(ref); !known {
		return failure(http.StatusBadRequest, fmt.Sprintf("Symbol %s not found on %s", ref.Symbol, ref.Exchange))
	}
	if market.Lookup(ref.Exchange).Trading == market.No {
		return failure(http.StatusBadRequest, fmt.Sprintf("Orders cannot be placed on %s, so no charges apply to it", ref.Exchange))
	}
	value := value(body, "quantity").Mul(value(body, "price"))
	part := func(rate string) decimal.Decimal { return value.Mul(decimal.RequireFromString(rate)).Round(2) }
	brokerage, transaction, regulator := decimal.NewFromInt(20), part("0.0003"), part("0.000001")
	taxes := []decimal.Decimal{brokerage.Add(transaction).Mul(decimal.RequireFromString("0.18")).Round(2), part("0.001"), part("0.00003")}
	total := decimal.Sum(brokerage, slices.Concat(taxes, []decimal.Decimal{transaction, regulator})...)
	return success(object{"data": object{
		"symbol": ref.Symbol, "exchange": ref.Exchange, "product": body["product"], "action": body["action"],
		"quantity": body["quantity"], "price": body["price"], "segment": "options", "trade_value": num(value.Round(2)),
		"charges": object{
			"total": num(total), "brokerage": num(brokerage),
			"taxes":         object{"gst": num(taxes[0]), "stt": num(taxes[1]), "stamp_duty": num(taxes[2])},
			"other_charges": object{"transaction": num(transaction), "clearing": 0, "ipft": 0, "sebi_turnover": num(regulator)},
		},
	}})
}
