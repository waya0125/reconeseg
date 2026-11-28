// SPDX-License-Identifier: MIT
// Copyright (c) 2026 waya0125

package usbfs

import (
	"fmt"
	"os"
)

// MaxPacketSize は機器ファイルの記述子から、エンドポイントの最大パケット長を読む。
// 機器ファイルを読むと、機器記述子のあとに構成記述子が全部続いて出てくる。
func MaxPacketSize(path string, endpoint uint8) (int, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	return maxPacketSize(data, endpoint)
}

func maxPacketSize(data []byte, endpoint uint8) (int, error) {
	for i := 0; i+2 <= len(data); {
		n := int(data[i])
		if n < 2 || i+n > len(data) {
			break
		}
		// 5 はエンドポイント記述子
		if data[i+1] == 5 && n >= 7 && data[i+2] == endpoint {
			return int(data[i+4]) | int(data[i+5]&0x07)<<8, nil
		}
		i += n
	}
	return 0, fmt.Errorf("エンドポイント %#02x の記述子が無い", endpoint)
}
