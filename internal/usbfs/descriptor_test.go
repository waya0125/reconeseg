// SPDX-License-Identifier: MIT
// Copyright (c) 2026 waya0125

package usbfs

import "testing"

func TestMaxPacketSize(t *testing.T) {
	data := []byte{
		// 機器記述子（中身は使わない）
		18, 1, 0, 2, 0, 0, 0, 64, 0x7f, 0x18, 0x01, 0x02, 0, 0, 1, 2, 3, 1,
		// 構成記述子
		9, 2, 32, 0, 1, 1, 0, 0x80, 250,
		// インターフェース記述子
		9, 4, 0, 0, 2, 0xff, 0xff, 0xff, 0,
		// EP1 IN バルク 512
		7, 5, 0x81, 2, 0x00, 0x02, 0,
		// EP2 OUT バルク 512
		7, 5, 0x02, 2, 0x00, 0x02, 0,
	}
	for _, c := range []struct {
		ep   uint8
		want int
	}{{0x81, 512}, {0x02, 512}} {
		got, err := maxPacketSize(data, c.ep)
		if err != nil || got != c.want {
			t.Errorf("ep %#x: %d, %v（%d のはず）", c.ep, got, err, c.want)
		}
	}
	if _, err := maxPacketSize(data, 0x83); err == nil {
		t.Error("無いエンドポイントで失敗しない")
	}
}
