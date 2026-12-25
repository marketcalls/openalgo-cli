// Command cmd is a made-up OpenAlgo server for trying the scalping terminal by
// hand. No order leaves this computer. It is not part of the release.
//
//	go run ./internal/fakeoa/cmd
//
// It prints the environment variables to set in another terminal, moves its
// prices by itself, and reads commands that make it misbehave.
package main

import (
	"bufio"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/marketcalls/openalgo-cli/internal/fakeoa"
	"github.com/marketcalls/openalgo-cli/internal/market"
)

func main() {
	listen := flag.String("listen", "127.0.0.1:5990", "address for the REST API and the WebSocket")
	many := flag.Int("stocks", 0, "how many made-up stocks to add")
	flag.Parse()
	if err := serve(*listen, *many); err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
}

func serve(listen string, many int) error {
	today := market.DateOf(time.Now(), time.Local)
	contracts := append(fakeoa.ContractsFrom(today.AddDays(2), today.AddDays(9)), stocks(many)...)
	server := fakeoa.New(fakeoa.Config{Contracts: contracts})
	defer server.Close()
	fill(server, contracts)
	address, err := server.Listen(listen)
	if err != nil {
		return err
	}
	c := &console{server: server, contracts: contracts}
	c.walking.Store(true)
	go func() {
		for range time.Tick(250 * time.Millisecond) {
			if c.walking.Load() {
				c.step()
			}
		}
	}()

	fmt.Printf("A made-up OpenAlgo server in live mode. In another terminal:\n\n"+
		"  export OPENALGO_HOST=http://%[1]s\n  export OPENALGO_WS_URL=ws://%[1]s\n  export OPENALGO_API_KEY=%[2]s\n\n"+
		"Type help for the commands, or quit.\n", address, fakeoa.Key)
	lines := bufio.NewScanner(os.Stdin)
	for lines.Scan() {
		if lines.Text() == "quit" {
			return nil
		}
		if answer := c.run(lines.Text()); answer != "" {
			fmt.Println(answer)
		}
	}
	return lines.Err()
}
