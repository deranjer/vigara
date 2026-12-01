// Command tplink-check runs a one-shot TP-Link protocol or telemetry check.
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/deranjer/vigara/internal/tplink"
)

func main() {
	address := flag.String("address", "", "private IP address and HTTP management port")
	probe := flag.Bool("probe", false, "check protocol compatibility without logging in")
	flag.Parse()
	if err := run(*address, *probe); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(address string, probe bool) error {
	client, err := tplink.New(address)
	if err != nil {
		return err
	}
	if probe {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := client.CheckCompatibility(ctx); err != nil {
			return err
		}
		fmt.Println("Router advertises SG CLS L1 STAGE2. No login attempted.")
		return nil
	}

	if stat, err := os.Stdin.Stat(); err != nil || stat.Mode()&os.ModeCharDevice != 0 {
		return errors.New("pipe the local router password from a masked prompt")
	}
	// Preserve spaces in the password and remove only the terminal line ending.
	reader := bufio.NewReaderSize(os.Stdin, 1024)
	password, err := reader.ReadSlice('\n')
	if err != nil && err != io.EOF {
		return errors.New("could not read the local password")
	}
	defer clear(password)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	snapshot, err := client.Read(ctx, bytes.TrimSuffix(bytes.TrimSuffix(password, []byte("\n")), []byte("\r")))
	if snapshot.Router != nil || snapshot.Mesh != nil {
		encoder := json.NewEncoder(os.Stdout)
		encoder.SetIndent("", "  ")
		if encodeErr := encoder.Encode(snapshot); encodeErr != nil {
			return errors.Join(err, encodeErr)
		}
	}
	return err
}
