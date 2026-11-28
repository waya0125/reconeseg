// SPDX-License-Identifier: MIT
// Copyright (c) 2026 waya0125

// Package siano は Siano Mobile Silicon の SMS1xxx（Nova など）を usbfs から直接動かす。
//
// やり取りは「メッセージ」（8 バイトの頭と中身）で、バルクの OUT（EP2）へ送り、
// 返事・知らせ・TS は全部バルクの IN（EP1）に 1 転送 1 メッセージで届く。
// 手順と値は Linux の drivers/media/common/siano・drivers/media/usb/siano
// （GPL-2.0）を読んで調べたもので、コードは書き下ろし。
package siano

import (
	"encoding/binary"
	"errors"
	"fmt"
)

// メッセージの種類（smscoreapi.h の MSG_SMS_*）
const (
	msgInitDeviceReq       = 578
	msgInitDeviceRes       = 579
	msgAddPIDFilterReq     = 601
	msgAddPIDFilterRes     = 602
	msgRemovePIDFilterReq  = 603
	msgRemovePIDFilterRes  = 604
	msgGetStatisticsReq    = 615
	msgGetStatisticsRes    = 616
	msgGetStatisticsExReq  = 653
	msgGetStatisticsExRes  = 654
	msgSleepResumeCompInd  = 655
	msgDataDownloadReq     = 660
	msgDataDownloadRes     = 661
	msgDataValidityReq     = 662
	msgDataValidityRes     = 663
	msgSWDownloadTriggerRq = 664
	msgSWDownloadTriggerRs = 665
	msgGetVersionExReq     = 668
	msgGetVersionExRes     = 669
	msgDVBTBDAData         = 693
	msgSWReloadStartReq    = 702
	msgSWReloadStartRes    = 703
	msgSWReloadExecReq     = 704
	msgISDBTTuneReq        = 776
	msgISDBTTuneRes        = 777
	msgTransmissionInd     = 782
	msgSignalDetectedInd   = 827
	msgTSEEnableReq        = 866
	msgTSEEnableRes        = 867
	msgNoSignalInd         = 828
)

// 送り先・送り元の番号
const (
	hifTask         = 11
	bdaControlMsgID = 201
)

// 動作モード（SMS_DEVICE_MODE）
const (
	ModeISDBT    = 5
	ModeISDBTBDA = 6
)

// bwISDBT1Seg は ISDB-T の 1 セグメント受信（BW_ISDBT_1SEG）
const bwISDBT1Seg = 4

// crystalHz は Nova の水晶（12 MHz。ファーム名の 12mhz と同じ）
const crystalHz = 12000000

const (
	headerSize = 8
	// flagSplit は、中身が転送の途中（alignment + 下位 2 ビット）から始まる印（MSG_HDR_FLAG_SPLIT_MSG）
	flagSplit = 4
	// maxPayload はファームを送るときの 1 メッセージの中身（SMS_MAX_PAYLOAD_SIZE）
	maxPayload = 240
)

// Message は受け取った 1 メッセージ。
type Message struct {
	Type    uint16
	Src     uint8
	Dst     uint8
	Flags   uint16
	Payload []byte
}

// encode は送るメッセージを作る。data は 32 ビットの値の並びとして中身に入る。
func encode(typ uint16, src uint8, data ...uint32) []byte {
	b := make([]byte, headerSize+4*len(data))
	putHeader(b, typ, src)
	for i, v := range data {
		binary.LittleEndian.PutUint32(b[headerSize+4*i:], v)
	}
	return b
}

func putHeader(b []byte, typ uint16, src uint8) {
	binary.LittleEndian.PutUint16(b[0:], typ)
	b[2] = src
	b[3] = hifTask
	binary.LittleEndian.PutUint16(b[4:], uint16(len(b)))
	binary.LittleEndian.PutUint16(b[6:], 0)
}

// parseMessage は 1 転送ぶんの受信データからメッセージを取り出す。
// alignment は IN エンドポイントの最大パケット長から頭の 8 バイトを引いたもの（smsusb と同じ）。
func parseMessage(buf []byte, alignment int) (Message, error) {
	if len(buf) < headerSize {
		return Message{}, fmt.Errorf("短すぎる受信（%d バイト）", len(buf))
	}
	m := Message{
		Type:  binary.LittleEndian.Uint16(buf[0:]),
		Src:   buf[2],
		Dst:   buf[3],
		Flags: binary.LittleEndian.Uint16(buf[6:]),
	}
	length := int(binary.LittleEndian.Uint16(buf[4:]))
	if length < headerSize || length > len(buf) {
		return Message{}, fmt.Errorf("メッセージ %d の長さ %d が受信 %d バイトと合わない", m.Type, length, len(buf))
	}
	offset := 0
	if alignment > 0 && m.Flags&flagSplit != 0 {
		offset = alignment + int(m.Flags>>8)&3
		if offset+length > len(buf) {
			return Message{}, fmt.Errorf("メッセージ %d のずらし %d・長さ %d が受信 %d バイトを越える", m.Type, offset, length, len(buf))
		}
	}
	m.Payload = buf[offset+headerSize : offset+length]
	return m, nil
}

// u32 は中身の i 番目の 32 ビット値。足りなければ 0。
func (m Message) u32(i int) uint32 {
	if len(m.Payload) < 4*(i+1) {
		return 0
	}
	return binary.LittleEndian.Uint32(m.Payload[4*i:])
}

// Version は MSG_SMS_GET_VERSION_EX_RES の中身。
type Version struct {
	ChipModel          uint16
	Step, MetalFix     uint8
	FirmwareID         uint8 // 0xFF なら ROM（ファームがまだ無い）。ほかは動いているファームのモード
	SupportedProtocols uint8 // 動いているファームが受けられるモードのビット
	Major, Minor       uint8
	Patch, FieldPatch  uint8
	ROMMajor, ROMMinor uint8
	Label              string
}

// ROM はファームがまだ送られていないこと。
func (v Version) ROM() bool { return v.FirmwareID == 0xFF }

// Supports は、動いているファームが mode を受けられるか。
func (v Version) Supports(mode int) bool {
	return !v.ROM() && (int(v.FirmwareID) == mode || v.SupportedProtocols&(1<<mode) != 0)
}

// FWVersion は統計の要求の種類を選ぶのに使う版（smscore と同じく ROM の版から作る）。
func (v Version) FWVersion() uint16 { return uint16(v.ROMMajor)<<8 | uint16(v.ROMMinor) }

func (v Version) String() string {
	fw := "ROM"
	if !v.ROM() {
		fw = fmt.Sprintf("mode %d", v.FirmwareID)
	}
	return fmt.Sprintf("chip %#04x step %d, firmware %s (protocols %#02x) %d.%d.%d.%d, rom %d.%d %q",
		v.ChipModel, v.Step, fw, v.SupportedProtocols, v.Major, v.Minor, v.Patch, v.FieldPatch,
		v.ROMMajor, v.ROMMinor, v.Label)
}

func parseVersion(p []byte) (Version, error) {
	if len(p) < 14 {
		return Version{}, errors.New("版の返事が短すぎる")
	}
	v := Version{
		ChipModel: binary.LittleEndian.Uint16(p[0:]),
		Step:      p[2], MetalFix: p[3],
		FirmwareID: p[4], SupportedProtocols: p[5],
		Major: p[6], Minor: p[7], Patch: p[8], FieldPatch: p[9],
		ROMMajor: p[10], ROMMinor: p[11],
	}
	if len(p) > 14 {
		label := p[14:]
		if len(label) > 34 {
			label = label[:34]
		}
		for i, c := range label {
			if c == 0 {
				label = label[:i]
				break
			}
		}
		v.Label = string(label)
	}
	return v, nil
}

// Stats は ISDB-T の受信の状態（sms_isdbt_stats / sms_isdbt_stats_ex の頭の部分）。
type Stats struct {
	RFLocked    bool
	DemodLocked bool
	SNR         int32 // dB
	RSSI        int32 // dBm
	Frequency   uint32
	ModemState  uint32
	Partial     bool
}

func parseStats(p []byte) (Stats, error) {
	if len(p) < 4*13 {
		return Stats{}, fmt.Errorf("統計の返事が短すぎる（%d バイト）", len(p))
	}
	at := func(i int) uint32 { return binary.LittleEndian.Uint32(p[4*i:]) }
	s := Stats{
		RFLocked:    at(2) != 0,
		DemodLocked: at(3) != 0,
		SNR:         int32(at(5)),
		RSSI:        int32(at(6)),
		Frequency:   at(9),
		ModemState:  at(12),
	}
	if len(p) >= 4*16 {
		s.Partial = at(15) != 0
	}
	return s, nil
}
