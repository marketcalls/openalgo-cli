package cmd

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/marketcalls/openalgo-cli/internal/client"
	"github.com/marketcalls/openalgo-cli/internal/wire"
)

// exitSomeFailed is the exit code when some orders of a list failed and others were
// placed, which can leave a position without its hedge. When all of them failed it is
// exitAPIError, as for a single order.
const exitSomeFailed = 3

// ordersFailedError reports failed orders in the reply to a list of them. OpenAlgo
// answers such a list with success whatever became of the orders in it.
type ordersFailedError struct {
	*client.APIError
	code int
}

func (e *ordersFailedError) ExitCode() int { return e.code }

// orderResult is one entry of "results". A leg of an options order that was split has
// the orders it was split into in SplitResults, and counts as a success when a single
// one of them worked.
type orderResult struct {
	Status       wire.Text     `json:"status"`
	Message      wire.Text     `json:"message"`
	Symbol       wire.Text     `json:"symbol"`
	Leg          wire.Text     `json:"leg"`
	OrderNum     wire.Text     `json:"order_num"`
	SplitResults []orderResult `json:"split_results"`
}

// failedOrders returns an *ordersFailedError when orders in the reply failed, or nil.
func failedOrders(data any) error {
	raw, _ := data.(json.RawMessage)
	var reply struct {
		Results []orderResult `json:"results"`
	}
	if wire.Decode(raw, &reply) != nil {
		return nil
	}
	total := 0
	var failed []string
	count := func(result orderResult, name string) {
		total++
		if result.Status != statusSuccess {
			failed = append(failed, name+": "+wire.Line(string(result.Message)))
		}
	}
	for i, result := range reply.Results {
		name := result.name(fmt.Sprintf("order %d", i+1))
		if len(result.SplitResults) == 0 {
			count(result, name)
		}
		for _, part := range result.SplitResults {
			count(part, name+", "+part.name("a part"))
		}
	}
	if len(failed) == 0 {
		return nil
	}

	const shown = 3
	reasons := strings.Join(failed[:min(len(failed), shown)], "; ")
	if more := len(failed) - shown; more > 0 {
		reasons += fmt.Sprintf("; and %d more", more)
	}
	hint, code := "The other orders were placed, so never send the whole list again. ", exitSomeFailed
	if len(failed) == total {
		hint, code = "", exitAPIError
	}
	hint += "Every order is in results on stdout. When the message of a failed one says that it may have been placed, look at the order book before sending it again: `openalgo order list`."
	apiErr := client.NewError(fmt.Sprintf("%d of %d orders failed: %s", len(failed), total, reasons), hint)
	apiErr.StatusCode = http.StatusOK
	return &ordersFailedError{apiErr, code}
}

// name is what tells an order from the others in the list.
func (r orderResult) name(otherwise string) string {
	switch {
	case r.Leg != "" && r.Symbol != "":
		return "leg " + string(r.Leg) + " " + wire.Line(string(r.Symbol))
	case r.Leg != "":
		return "leg " + string(r.Leg)
	case r.OrderNum != "":
		return "order " + string(r.OrderNum)
	case r.Symbol != "":
		return wire.Line(string(r.Symbol))
	}
	return otherwise
}
