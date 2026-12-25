// Package market describes exchanges and the instruments traded on them:
// symbols, expiries, strikes, lot and tick sizes, and the arithmetic of prices
// and quantities.
//
// It may hold facts and do calculations. It may not do any I/O, start
// goroutines, read a clock, or hold state: every function takes what it needs.
//
// It is the only package that may compare exchange names. Everything another
// package needs to know about an exchange is a field of [Exchange], and adding
// an exchange means adding one row to the table in exchange.go. An exchange
// that is not in the table still works, with every fact marked unknown.
//
// # Unknown values
//
// Prices, lot sizes, tick sizes, freeze quantities, strikes and multipliers are
// always above zero when they are known, so a zero [decimal.Decimal] means "not
// known" throughout this program. It never means "free", "no limit" or "at
// zero". Where zero is a real answer, such as a filled quantity or a volume,
// the type is [decimal.NullDecimal] and Valid says whether it is known.
//
// Never compare decimals with == and never put them in a map key: 1.5 and 1.50
// are equal numbers with different contents. Use Equal, and [Ref] or [Key].
package market
