// SPDX-License-Identifier: MIT
// Copyright (c) 2026 waya0125

// reconeseg は USB のワンセグチューナーで録るコマンド（recpt1 と同じ「チャンネル 秒 出力先」の形）。
package main

import (
	"os"

	"github.com/waya0125/reconeseg/internal/cli"
)

func main() {
	os.Exit(cli.Main("reconeseg", os.Args[1:]))
}
