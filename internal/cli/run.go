// SPDX-License-Identifier: MIT
// Copyright (c) 2026 waya0125

package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/waya0125/reconeseg/internal/tscheck"
)

// Main はコマンドの入口。終わりのコードを返す。
func Main(name string, args []string) int {
	o, err := parseArgs(name, args, os.Stderr)
	if err != nil {
		if !errors.Is(err, flag.ErrHelp) {
			fmt.Fprintln(os.Stderr, err)
		}
		return 1
	}
	if err := run(o, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return o.exitCode
}

func run(o *options, log io.Writer) error {
	t, err := openTuner(o, log)
	if err != nil {
		return err
	}
	defer t.Close()
	fmt.Fprintf(log, "device: %s\n", t.Path())

	if err := t.Tune(o.channel, o, log); err != nil {
		return err
	}
	fmt.Fprintf(log, "channel: %d (%d Hz)\n", o.channel, o.frequency())
	waitLock(t, time.Duration(o.lockWait*float64(time.Second)), log)
	t.StartTS(o, log)

	var out io.Writer = os.Stdout
	if o.output != "-" {
		file, err := os.Create(o.output)
		if err != nil {
			return err
		}
		defer file.Close()
		out = file
	}

	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGINT, syscall.SIGTERM, syscall.SIGPIPE)
	defer signal.Stop(signals)

	fmt.Fprintln(log, "Output ts file.")
	start := time.Now()
	var deadline <-chan time.Time
	if o.seconds > 0 {
		timer := time.NewTimer(time.Duration(o.seconds) * time.Second)
		defer timer.Stop()
		deadline = timer.C
	}
	var stats *tscheck.Stats
	if o.stats {
		stats = tscheck.New()
	}
	align := &aligner{}
	var written int64
	var writeErr error
loop:
	for {
		select {
		case <-deadline:
			break loop
		case s := <-signals:
			fmt.Fprintf(log, "interrupted (%v).\n", s)
			break loop
		case chunk, ok := <-t.TS():
			if !ok {
				fmt.Fprintln(log, "the USB stream ended.")
				break loop
			}
			packets := align.feed(chunk)
			if len(packets) == 0 {
				continue
			}
			if stats != nil {
				stats.Add(packets)
			}
			if _, err := out.Write(packets); err != nil {
				writeErr = err
				break loop
			}
			written += int64(len(packets))
		}
	}
	elapsed := time.Since(start)
	if writeErr != nil {
		fmt.Fprintf(log, "write failed: %v\n", writeErr)
		o.exitCode = 1
	}
	if align.skipped > 0 {
		fmt.Fprintf(log, "TS: skipped %d bytes to find sync\n", align.skipped)
	}
	fmt.Fprintln(log, "done.")
	fmt.Fprintf(log, "Rec time: %.6f sec. (%d bytes)\n", elapsed.Seconds(), written)
	if text, _, err := t.Signal(); err == nil {
		fmt.Fprintln(log, text)
	}
	if stats != nil {
		stats.Print(log, 8)
	}
	return nil
}

// aligner は届いたデータを 188 バイトの TS パケットの境目にそろえる。
type aligner struct {
	rest    []byte
	skipped int
}

const packetSize = 188

func (a *aligner) feed(chunk []byte) []byte {
	buf := append(a.rest, chunk...)
	a.rest = nil
	out := make([]byte, 0, len(buf))
	i := 0
	for i+packetSize <= len(buf) {
		// パケットの頭が同期バイトで、次のパケットの頭も同期バイト（届いていれば）なら 1 パケット出す。
		// 途中で区切りがずれても（転送の欠けなど）、そこから探し直す
		if buf[i] == 0x47 && (i+2*packetSize > len(buf) || buf[i+packetSize] == 0x47) {
			out = append(out, buf[i:i+packetSize]...)
			i += packetSize
			continue
		}
		i++
		a.skipped++
	}
	if i < len(buf) {
		a.rest = append([]byte(nil), buf[i:]...)
	}
	return out
}
