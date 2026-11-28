// SPDX-License-Identifier: MIT
// Copyright (c) 2026 waya0125

package siano

import (
	"encoding/binary"
	"fmt"
	"os"
)

// Firmware は Siano のファーム（.inp）。
// 頭の 12 バイトが checksum・length・start_address（どれも 32 ビット・リトルエンディアン）で、そのあとが中身。
type Firmware struct {
	Checksum uint32
	Length   uint32
	Start    uint32
	Payload  []byte
}

// ISDB-T 用のファームの名前。
// FirmwareName は linux-firmware に再配布可として入っている Hauppauge 向けの ISDB-T ファーム（"ISDBT 01.03.08.01"）で、
// KDK-ONESEG-MINI/U2 の実機で TS が出たもの。
// FirmwareNameNovaB は Linux の smsmdtv が Nova B の ISDB-T で探す名前（付属 CD 版の "ISDBT 02.00.44AES" は TS を出さなかった）。
const (
	FirmwareName      = "sms1xxx-hcw-55xxx-isdbt-02.fw"
	FirmwareNameNovaB = "isdbt_nova_12mhz_b0.inp"
)

// LoadFirmware はファームのファイルを読む。
func LoadFirmware(path string) (*Firmware, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	fw, err := ParseFirmware(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return fw, nil
}

// ParseFirmware はファームの中身を確かめて分ける。
func ParseFirmware(data []byte) (*Firmware, error) {
	if len(data) < 12+4 {
		return nil, fmt.Errorf("ファームが短すぎる（%d バイト）", len(data))
	}
	fw := &Firmware{
		Checksum: binary.LittleEndian.Uint32(data[0:]),
		Length:   binary.LittleEndian.Uint32(data[4:]),
		Start:    binary.LittleEndian.Uint32(data[8:]),
		Payload:  data[12:],
	}
	if fw.Length == 0 || int(fw.Length) > len(fw.Payload) {
		return nil, fmt.Errorf("ファームの頭の長さ %d が中身 %d バイトと合わない（Siano の .inp ではない？）", fw.Length, len(fw.Payload))
	}
	return fw, nil
}

// Sum は中身を 32 ビットずつ足したもの（smscore が確かめのために計算するのと同じ）。
func (fw *Firmware) Sum() uint32 {
	var sum uint32
	for i := 0; i+4 <= int(fw.Length); i += 4 {
		sum += binary.LittleEndian.Uint32(fw.Payload[i:])
	}
	return sum
}

// downloadMessages はファームを MSG_SMS_DATA_DOWNLOAD_REQ の並びにする。
// 中身は 240 バイトずつ、送り先の番地を足しながら送る。
func (fw *Firmware) downloadMessages(addr uint32) [][]byte {
	var msgs [][]byte
	for rest := fw.Payload; len(rest) > 0; {
		n := min(len(rest), maxPayload)
		b := make([]byte, headerSize+4+n)
		putHeader(b, msgDataDownloadReq, 0)
		binary.LittleEndian.PutUint32(b[headerSize:], addr)
		copy(b[headerSize+4:], rest[:n])
		msgs = append(msgs, b)
		rest = rest[n:]
		addr += uint32(n)
	}
	return msgs
}
