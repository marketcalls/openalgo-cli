package engine

import "github.com/marketcalls/openalgo-cli/internal/trade"

// The server answers a wrong key and an ended broker login with the same words, and
// those name only the key. Login sessions end far more often than keys go wrong, so
// neither is ever named alone.
const (
	keyRefused  = "the server refused the key: either the broker login has ended or the key is wrong"
	logIn       = "Log in to the broker in OpenAlgo, or run openalgo doctor"
	otherSymbol = "Press / to open another symbol"
	noAnswer    = "the server does not answer"
)

// whyNot says why a read failed.
func whyNot(err error) string {
	if trade.FailureOf(err) == trade.FailureRefused {
		return keyRefused
	}
	return err.Error()
}

// adviceFor says what to do when a symbol could not be opened.
func adviceFor(err error) string {
	switch trade.FailureOf(err) {
	case trade.FailureRefused:
		return logIn
	case trade.FailureUnreachable:
		return "Look whether OpenAlgo runs, then press / to try again"
	case trade.FailureRateLimited, trade.FailureServer, trade.FailureBadReply:
		return "Press / to try again"
	}
	return otherSymbol
}

// short is why the last read failed, in the few words that fit the status line, or
// otherwise when it was for no known reason.
func short(failure trade.Failure, otherwise string) string {
	switch failure {
	case trade.FailureRefused:
		return "broker logged out, or a wrong key"
	case trade.FailureUnreachable:
		return noAnswer
	}
	return otherwise
}
