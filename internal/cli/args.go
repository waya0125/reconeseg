// SPDX-License-Identifier: MIT
// Copyright (c) 2026 waya0125

// Package cli は reconeseg のコマンド（recpt1 と同じ「チャンネル 秒 出力先」の形）。
package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/waya0125/reconeseg/internal/siano"
)

type options struct {
	device   string
	index    int
	firmware string
	pids     []uint16
	stats    bool
	trace    bool
	siano    siano.Options
	freq     uint
	lockWait float64

	channel  int
	seconds  int // 0 なら止められるまで
	output   string
	exitCode int
}

// allPIDs は Siano の PID フィルターで「全部通す」を表す値。
const allPIDs = 0x2000

const usageText = `使い方: %s [オプション] チャンネル 秒 出力先
  チャンネル  13〜62（地デジの UHF。ワンセグを受ける）
  秒          録る長さ。- なら止められるまで
  出力先      書き出すファイル。- なら標準出力

オプション:
`

// frequency は UHF のチャンネルの中心周波数（Hz）。13ch が 473+1/7 MHz、1ch ごとに 6 MHz。
func frequency(ch int) uint32 {
	return uint32(473142857 + (ch-13)*6000000)
}

func parseChannel(s string) (int, error) {
	ch, err := strconv.Atoi(strings.TrimPrefix(strings.ToUpper(s), "T"))
	if err != nil || ch < 13 || ch > 62 {
		return 0, fmt.Errorf("チャンネル %q が読めない（13〜62）", s)
	}
	return ch, nil
}

func parsePIDs(s string) ([]uint16, error) {
	switch strings.ToLower(s) {
	case "all":
		return []uint16{allPIDs}, nil
	case "none", "":
		return nil, nil
	}
	var pids []uint16
	for _, f := range strings.Split(s, ",") {
		v, err := strconv.ParseUint(strings.TrimSpace(f), 0, 16)
		if err != nil || v > 0x2000 {
			return nil, fmt.Errorf("PID %q が読めない（例: 0x0,0x1fc8 か all・none）", f)
		}
		pids = append(pids, uint16(v))
	}
	return pids, nil
}

func parseArgs(name string, args []string, stderr io.Writer) (*options, error) {
	o := &options{}
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprintf(stderr, usageText, name)
		fs.PrintDefaults()
		fmt.Fprintln(stderr, "\n対応機種:")
		for _, m := range models {
			state := "使える"
			if m.open == nil {
				state = "まだ使えない（制御の手順を調べている途中）"
			}
			fmt.Fprintf(stderr, "  %s  %s: %s\n", m.id, m.name, state)
		}
	}
	var pids string
	var crystal, segment uint
	fs.StringVar(&o.device, "device", "", "使う機器ファイル（/dev/bus/usb/BBB/DDD）。空なら --index で選ぶ")
	fs.IntVar(&o.index, "index", -1, "対応機種を見つけた順（0 から）で選ぶ。-1 なら空いているもの")
	fs.StringVar(&o.firmware, "firmware", "", "（Siano）ファームのファイル。空なら RECONESEG_FIRMWARE・/usr/local/lib/reconeseg・/lib/firmware の isdbt_nova_12mhz_b0.inp")
	fs.StringVar(&pids, "pid", "all", "（Siano）通す PID。all（0x2000 で全部）・none（フィルターを足さない）・0x0,0x1fc8 のような並び")
	fs.BoolVar(&o.stats, "stats", false, "終わりに TS のヘッダーを数えた結果（同期・TEI・連続カウンター・PID・PAT の TSID）を書く")
	fs.BoolVar(&o.trace, "trace", false, "機器とのやり取り（TS 以外）を書く（調べる用）")
	fs.UintVar(&o.freq, "freq", 0, "（調べる用）チャンネルの代わりに、この周波数（Hz）で選ぶ")
	fs.IntVar(&o.siano.Mode, "siano-mode", 0, "（調べる用・Siano）INIT_DEVICE のモード（5=ISDB-T、6=ISDB-T BDA）。0 なら自動")
	fs.IntVar(&o.siano.Bandwidth, "siano-bw", -1, "（調べる用・Siano）ISDBT_TUNE の帯域の値（4=1 セグ、5=3 セグ、2=6 MHz）。-1 なら 4")
	fs.UintVar(&crystal, "siano-crystal", 0, "（調べる用・Siano）ISDBT_TUNE の水晶（Hz）。0 なら 12000000")
	fs.UintVar(&segment, "siano-segment", 0, "（調べる用・Siano）ISDBT_TUNE のセグメント番号")
	fs.BoolVar(&o.siano.SourceZero, "siano-src0", false, "（調べる用・Siano）制御のメッセージを送り元 0 で送る（既定は 201）")
	fs.BoolVar(&o.siano.Reload, "siano-reload", false, "（Siano）ファームがもう動いていても --firmware のファームに入れ替える")
	fs.IntVar(&o.siano.StatsEx, "siano-stats-ex", 0, "（調べる用・Siano）1=GET_STATISTICS_EX だけ、-1=GET_STATISTICS だけ、0=EX を先に試す")
	fs.BoolVar(&o.siano.NoTSE, "siano-no-tse", false, "（調べる用・Siano）TS を出す前の TSE_ENABLE を送らない")
	fs.Float64Var(&o.lockWait, "lock-wait", 5, "選局のあと、復調が固まるのを待つ秒数")
	if err := fs.Parse(args); err != nil {
		return nil, err
	}
	if fs.NArg() != 3 {
		fs.Usage()
		return nil, errors.New("チャンネル・秒・出力先の 3 つを渡す")
	}
	o.siano.Crystal = uint32(crystal)
	o.siano.Segment = uint32(segment)
	var err error
	if o.pids, err = parsePIDs(pids); err != nil {
		return nil, err
	}
	if o.channel, err = parseChannel(fs.Arg(0)); err != nil {
		return nil, err
	}
	if fs.Arg(1) != "-" {
		if o.seconds, err = strconv.Atoi(fs.Arg(1)); err != nil || o.seconds <= 0 {
			return nil, fmt.Errorf("秒 %q が読めない", fs.Arg(1))
		}
	}
	o.output = fs.Arg(2)
	if o.device != "" && o.index >= 0 {
		return nil, errors.New("--device と --index は一緒に使えない")
	}
	return o, nil
}

// frequency は選ぶ周波数（--freq があればそれ）。
func (o *options) frequency() uint32 {
	if o.freq != 0 {
		return uint32(o.freq)
	}
	return frequency(o.channel)
}
