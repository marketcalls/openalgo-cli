package cmd

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"

	"github.com/marketcalls/openalgo-cli/internal/api"
	"github.com/marketcalls/openalgo-cli/internal/client"
	"github.com/marketcalls/openalgo-cli/internal/cmdutil"
	"github.com/marketcalls/openalgo-cli/internal/output"
	"github.com/spf13/cobra"
)

const dryRunUsage = "Print the request body without sending it; the API key is never printed"

// fetchCmd creates a command that fetches data and renders it.
// All OAS flags (path, query, body) are auto-registered from the Op, and
// mutating ops get a --dry-run flag.
func fetchCmd(use string, op api.Op, fetch func(cmd *cobra.Command, args []string) (any, error), configure ...func(*cobra.Command)) *cobra.Command {
	cmd := &cobra.Command{
		Use:     use,
		Short:   op.Summary,
		Long:    op.Long,
		Example: op.Example,
		Args:    cobra.NoArgs,
	}
	wireOp(cmd, op, fetch, configure)
	return cmd
}

// attachCmd mirrors fetchCmd but operates on an existing command. Used for
// parent group commands that are also directly runnable (e.g. `ping`).
func attachCmd(cmd *cobra.Command, op api.Op, fetch func(cmd *cobra.Command, args []string) (any, error), configure ...func(*cobra.Command)) {
	if op.Long != "" {
		cmd.Long = op.Long
	}
	if op.Example != "" {
		cmd.Example = op.Example
	}
	if cmd.Short == "" {
		cmd.Short = op.Summary
	}
	wireOp(cmd, op, fetch, configure)
}

func wireOp(cmd *cobra.Command, op api.Op, fetch func(cmd *cobra.Command, args []string) (any, error), configure []func(*cobra.Command)) {
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		if err := requireFlags(cmd, op); err != nil {
			return err
		}
		if note := opNotes[op.Name]; note != nil && !quietFlag {
			if text := note(cmd); text != "" {
				fmt.Fprintln(cmd.ErrOrStderr(), "Note:", text)
			}
		}
		data, err := fetch(cmd, args)
		if err != nil {
			return err
		}
		if op.Mutating {
			return renderWritten(cmd, data, data)
		}
		return renderData(cmd, data)
	}
	for _, fn := range configure {
		fn(cmd)
	}
	cmdutil.RegisterFlags(cmd, op.Flags, op.Name, nil)
	if op.Mutating && cmd.Flags().Lookup("dry-run") == nil {
		cmd.Flags().Bool("dry-run", false, dryRunUsage)
	}
}

// renderWritten prints the reply to a write, or the part of it in out, and says on
// stderr what a success does not say by itself: that an order was only queued, or
// that orders of a list failed.
func renderWritten(cmd *cobra.Command, reply, out any) error {
	noteQueued(cmd, reply)
	err := renderData(cmd, out)
	if failed := failedOrders(reply); failed != nil {
		if err != nil { // such as a wrong --jq, which matters less than an order
			fmt.Fprintln(cmd.ErrOrStderr(), "Error:", err)
		}
		return failed
	}
	return err
}

// noteQueued says on stderr when OpenAlgo queued an order for approval
// (Semi-Auto mode) instead of placing it. The reply is a success either way,
// so without the note a queued order is easy to take for a placed one.
func noteQueued(cmd *cobra.Command, data any) {
	raw, ok := data.(json.RawMessage)
	if !ok || quietFlag {
		return
	}
	id, queued := client.QueuedForApproval(raw)
	if !queued {
		return
	}
	pending := ""
	if id != "" {
		pending = " (pending order " + output.Printable(id) + ")"
	}
	fmt.Fprintf(cmd.ErrOrStderr(), "Order queued, not placed: approve it in the OpenAlgo Action Center%s.\n", pending)
}

// requireFlags validates that all OAS-required flags have been provided,
// that enum flags hold one of their allowed values, and any per-operation
// rule in opChecks. A CLI-supplied default (e.g. strategy=openalgo-cli)
// satisfies Required.
func requireFlags(cmd *cobra.Command, op api.Op) error {
	var req []string
	for _, f := range op.Flags {
		if f.Required && !f.CLIDefault {
			req = append(req, f.Name)
		}
	}
	if len(req) > 0 {
		if err := cmdutil.RequireAll(cmd, req...); err != nil {
			return err
		}
	}
	for _, f := range op.Flags {
		if err := cmdutil.CheckEnum(cmd, f); err != nil {
			return err
		}
	}
	if check := opChecks[op.Name]; check != nil {
		return check(cmd)
	}
	return nil
}

// opChecks holds client-side rules the spec cannot express, keyed by
// operation name. They run before the request (and before --dry-run
// prints), so mistakes surface without a round trip.
var opChecks = map[string]func(cmd *cobra.Command) error{
	"WhatsAppNotify":  checkWhatsAppNotify,
	"PlaceOrder":      checkTriggerPrice,
	"PlaceSmartOrder": checkTriggerPrice,
	"SplitOrder":      checkTriggerPrice,
	"ModifyOrder":     checkTriggerPrice,
	"OptionsOrder":    checkTriggerPrice,
}

// opNotes says on stderr, before the request and also with --dry-run, what a user may
// not expect of an operation, keyed by its name. "" means that there is nothing to say.
var opNotes = map[string]func(cmd *cobra.Command) string{
	"PlaceGTTOrder":  noteMarketGTT,
	"ModifyGTTOrder": noteMarketGTT,
	"ModifyOrder":    noteDisclosedQuantity,
}

// noteDisclosedQuantity: the server wants a disclosed quantity with every change of an
// order and does not say in the order book what it was, so nothing better than 0 can
// be sent for it.
func noteDisclosedQuantity(cmd *cobra.Command) string {
	if cmd.Flags().Changed("disclosed-quantity") {
		return ""
	}
	return "disclosed quantity 0 is sent with this change. If the order shows only a part of its quantity to the market, give --disclosed-quantity, or all of it can become visible."
}

// noteMarketGTT: a standing order at MARKET is the natural way to write a stop, but
// behind some brokers the server works out a limit from the price of today instead of
// the trigger. When the trigger is reached, the market is already beyond that limit.
func noteMarketGTT(cmd *cobra.Command) string {
	if !strings.EqualFold(cmdutil.Str(cmd, "pricetype"), "MARKET") || !strings.EqualFold(cmdutil.Str(cmd, "trigger-type"), "SINGLE") {
		return ""
	}
	return "some brokers turn a standing order of type MARKET into a limit order around today's price, so a stop may not trade when its trigger is reached. --pricetype LIMIT with a --price beyond the trigger is safer: below it for a SELL, above it for a BUY."
}

// checkTriggerPrice requires an explicit --trigger-price above 0 for SL and
// SL-M orders. The 0 default only makes sense for MARKET and LIMIT; the
// server accepts 0 and would forward it to the broker unchecked.
func checkTriggerPrice(cmd *cobra.Command) error {
	pt := cmdutil.Str(cmd, "pricetype")
	if !strings.EqualFold(pt, "SL") && !strings.EqualFold(pt, "SL-M") {
		return nil
	}
	if !cmd.Flags().Changed("trigger-price") {
		return fmt.Errorf("--trigger-price is required when --pricetype is %s", strings.ToUpper(pt))
	}
	s := strings.TrimSpace(cmdutil.Str(cmd, "trigger-price"))
	if v, err := strconv.ParseFloat(s, 64); err != nil || v <= 0 {
		return fmt.Errorf("--trigger-price must be above 0 when --pricetype is %s, got %q", strings.ToUpper(pt), s)
	}
	return nil
}

// checkWhatsAppNotify enforces exactly one recipient form and some content.
func checkWhatsAppNotify(cmd *cobra.Command) error {
	var set []string
	for _, name := range []string{"self", "username", "phone", "phones"} {
		// --self=false is the same as leaving --self out.
		if cmd.Flags().Changed(name) && (name != "self" || cmdutil.Bool(cmd, name)) {
			set = append(set, "--"+name)
		}
	}
	switch len(set) {
	case 0:
		return fmt.Errorf("one recipient is required: --self, --username, --phone, or --phones")
	case 1:
	default:
		return fmt.Errorf("use exactly one recipient form, got %s", strings.Join(set, " and "))
	}
	for _, name := range []string{"message", "image-path", "document-path"} {
		if cmd.Flags().Changed(name) {
			return nil
		}
	}
	return fmt.Errorf("nothing to send: pass --message, --image-path, or --document-path")
}

// expiryDashed matches DD-MMM-YY, the form `openalgo symbol expiry` prints.
var expiryDashed = regexp.MustCompile(`^\d{2}-[A-Za-z]{3}-\d{2}$`)

// normalizeExpiry converts DD-MMM-YY (27-OCT-26) to the DDMMMYY form
// (27OCT26) the option endpoints expect, so expiry output can be chained
// straight into option commands. Other values are left alone.
func normalizeExpiry(v any) any {
	s, ok := v.(string)
	if !ok || !expiryDashed.MatchString(s) {
		return v
	}
	return strings.ToUpper(strings.ReplaceAll(s, "-", ""))
}

// normalizeExpiries applies normalizeExpiry to expiry_date at the body root
// and inside arrays of objects (option legs).
func normalizeExpiries(body map[string]any) {
	for k, v := range body {
		if k == "expiry_date" {
			body[k] = normalizeExpiry(v)
			continue
		}
		if items, ok := v.([]any); ok {
			for _, item := range items {
				if m, ok := item.(map[string]any); ok {
					if e, ok := m["expiry_date"]; ok {
						m["expiry_date"] = normalizeExpiry(e)
					}
				}
			}
		}
	}
}

// flagIncluded reports whether a flag's value should be sent: either the
// user set it, or it carries a CLI-supplied default.
func flagIncluded(cmd *cobra.Command, f api.FlagDef) bool {
	return cmd.Flags().Lookup(f.Name) != nil && (cmd.Flags().Changed(f.Name) || f.CLIDefault)
}

// queryFromFlags builds url.Values from cobra flags using FlagDef metadata,
// replacing per-endpoint *ParamsFromFlags boilerplate with a single runtime helper.
func queryFromFlags(cmd *cobra.Command, op api.Op) url.Values {
	v := url.Values{}
	for _, f := range op.Flags {
		if f.Source != "query" || !flagIncluded(cmd, f) {
			continue
		}
		switch f.Type {
		case "int":
			v.Set(f.OASName, strconv.Itoa(cmdutil.Int(cmd, f.Name)))
		case "bool":
			v.Set(f.OASName, strconv.FormatBool(cmdutil.Bool(cmd, f.Name)))
		default:
			v.Set(f.OASName, cmdutil.CanonicalEnum(cmdutil.Str(cmd, f.Name), f.Completions))
		}
	}
	return v
}

// bodyFromFlags builds the JSON request body from Source=="body" flags.
// Values keep their JSON types: numbers go out as json.Number (so the exact
// text the user typed is sent, never a rounded float), and json/object flags
// are parsed from a literal, an @file path, or "-" for stdin. An object flag
// is merged into the body root; explicitly named flags win on conflict.
func bodyFromFlags(cmd *cobra.Command, op api.Op) (map[string]any, error) {
	body := map[string]any{}
	var merges []map[string]any
	for _, f := range op.Flags {
		if f.Source != "body" || !flagIncluded(cmd, f) {
			continue
		}
		switch f.Type {
		case "int":
			body[f.OASName] = cmdutil.Int(cmd, f.Name)
		case "bool":
			body[f.OASName] = cmdutil.Bool(cmd, f.Name)
		case "number":
			s := strings.TrimSpace(cmdutil.Str(cmd, f.Name))
			if _, err := strconv.ParseFloat(s, 64); err != nil || !json.Valid([]byte(s)) {
				return nil, fmt.Errorf("--%s: %q is not a number", f.Name, s)
			}
			body[f.OASName] = json.Number(s)
		case "json":
			val, err := parseJSONFlag(cmd, f.Name)
			if err != nil {
				return nil, err
			}
			body[f.OASName] = val
		case "array":
			val, err := parseJSONFlag(cmd, f.Name)
			if err != nil {
				return nil, err
			}
			if _, ok := val.([]any); !ok {
				return nil, fmt.Errorf("--%s must be a JSON array, e.g. '[...]' (literal, @file, or - for stdin)", f.Name)
			}
			body[f.OASName] = val
		case "object":
			val, err := parseJSONFlag(cmd, f.Name)
			if err != nil {
				return nil, err
			}
			obj, ok := val.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("--%s must be a JSON object, e.g. '{\"key\":\"value\"}'", f.Name)
			}
			merges = append(merges, obj)
		default:
			body[f.OASName] = cmdutil.CanonicalEnum(cmdutil.Str(cmd, f.Name), f.Completions)
		}
	}
	for _, obj := range merges {
		for k, v := range obj {
			if _, exists := body[k]; !exists {
				body[k] = v
			}
		}
	}
	normalizeExpiries(body)
	if err := checkPrices(op, body); err != nil {
		return nil, err
	}
	return body, nil
}

// checkPrices refuses LIMIT and SL orders without a price above 0, and basket items
// and option legs of type SL or SL-M without a trigger above 0: the server accepts 0
// and would forward it to the broker unchecked. A stop would then fail beside the
// entry it was meant for. It works on the finished body, because items and legs have
// no flags of their own; checkTriggerPrice covers the trigger that has one.
func checkPrices(op api.Op, body map[string]any) error {
	for _, f := range op.Flags {
		switch f.OASName {
		case "pricetype":
			pt, _ := body["pricetype"].(string)
			if pt == "" {
				pt = f.Default
			}
			// OCO orders take their prices from --stoploss and --target.
			trigger, _ := body["trigger_type"].(string)
			if !strings.EqualFold(trigger, "OCO") && missingLimitPrice(pt, body["price"]) {
				return fmt.Errorf("--price above 0 is required when --pricetype is %s", strings.ToUpper(pt))
			}
		case "orders", "legs":
			items, _ := body[f.OASName].([]any)
			for i, item := range items {
				m, _ := item.(map[string]any)
				pt, _ := m["pricetype"].(string)
				if missingLimitPrice(pt, m["price"]) {
					return fmt.Errorf("--%s: item %d (%s) needs a price above 0 because its pricetype is %s", f.Name, i+1, itemName(m), strings.ToUpper(pt))
				}
				if (strings.EqualFold(pt, "SL") || strings.EqualFold(pt, "SL-M")) && !aboveZero(m["trigger_price"]) {
					return fmt.Errorf("--%s: item %d (%s) needs a trigger_price above 0 because its pricetype is %s", f.Name, i+1, itemName(m), strings.ToUpper(pt))
				}
			}
		}
	}
	return nil
}

func missingLimitPrice(pricetype string, price any) bool {
	if !strings.EqualFold(pricetype, "LIMIT") && !strings.EqualFold(pricetype, "SL") {
		return false
	}
	return !aboveZero(price)
}

func aboveZero(price any) bool {
	v, err := strconv.ParseFloat(strings.TrimSpace(fmt.Sprint(price)), 64)
	return err == nil && !math.IsNaN(v) && !math.IsInf(v, 0) && v > 0
}

// itemName identifies a basket order by its symbol and an option leg by its
// strike offset and type.
func itemName(item map[string]any) string {
	var parts []string
	for _, k := range []string{"symbol", "offset", "option_type"} {
		if s, ok := item[k].(string); ok && s != "" {
			parts = append(parts, s)
		}
	}
	if len(parts) == 0 {
		return "no symbol"
	}
	return strings.Join(parts, " ")
}

// stdinReader is swapped out by tests.
var stdinReader io.Reader = os.Stdin

// parseJSONFlag reads a json/object flag value. "@path" reads a file, "-"
// reads stdin, anything else is parsed as literal JSON. Numbers are decoded
// as json.Number to round-trip exactly.
func parseJSONFlag(cmd *cobra.Command, name string) (any, error) {
	raw := strings.TrimSpace(cmdutil.Str(cmd, name))
	var data []byte
	switch {
	case raw == "-":
		b, err := io.ReadAll(stdinReader)
		if err != nil {
			return nil, fmt.Errorf("--%s: reading stdin: %w", name, err)
		}
		data = b
	case strings.HasPrefix(raw, "@"):
		b, err := os.ReadFile(raw[1:])
		if err != nil {
			return nil, fmt.Errorf("--%s: %w", name, err)
		}
		data = b
	default:
		data = []byte(raw)
	}

	dec := json.NewDecoder(bytes.NewReader(cmdutil.NormalizeText(data)))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, fmt.Errorf("--%s: invalid JSON: %w", name, err)
	}
	if dec.More() {
		return nil, fmt.Errorf("--%s: invalid JSON: unexpected data after the first value", name)
	}
	return v, nil
}
