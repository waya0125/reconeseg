// SPDX-License-Identifier: MIT
// Copyright (c) 2026 waya0125

package siano

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestEncode(t *testing.T) {
	got := encode(msgISDBTTuneReq, bdaControlMsgID, 473142857, bwISDBT1Seg, crystalHz, 0)
	want := []byte{
		0x08, 0x03, 201, 11, 24, 0, 0, 0, // 776, src 201, dst 11, 24 バイト, flags 0
		0x49, 0x96, 0x33, 0x1c, // 473142857
		4, 0, 0, 0,
		0x00, 0x1b, 0xb7, 0x00, // 12000000
		0, 0, 0, 0,
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("% x\n% x のはず", got, want)
	}
}

func TestParseMessage(t *testing.T) {
	b := encode(msgInitDeviceRes, 0, 0)
	// 転送は最大パケット長ぶんの余りが付いて届くことがある
	b = append(b, make([]byte, 20)...)
	m, err := parseMessage(b, 504)
	if err != nil {
		t.Fatal(err)
	}
	if m.Type != msgInitDeviceRes || len(m.Payload) != 4 {
		t.Fatalf("%+v", m)
	}
}

func TestParseMessageSplit(t *testing.T) {
	// MSG_HDR_FLAG_SPLIT_MSG: 中身は alignment + (flags>>8)&3 から始まり、頭の 8 バイトはそこへ写して読む
	const alignment = 504
	payload := bytes.Repeat([]byte{0x47, 1, 2, 3}, 47) // 188 バイト
	buf := make([]byte, alignment+2+headerSize+len(payload))
	binary.LittleEndian.PutUint16(buf[0:], msgDVBTBDAData)
	binary.LittleEndian.PutUint16(buf[4:], uint16(headerSize+len(payload)))
	binary.LittleEndian.PutUint16(buf[6:], flagSplit|2<<8)
	copy(buf[alignment+2+headerSize:], payload)
	m, err := parseMessage(buf, alignment)
	if err != nil {
		t.Fatal(err)
	}
	if m.Type != msgDVBTBDAData || !bytes.Equal(m.Payload, payload) {
		t.Fatalf("type %d, %d バイト", m.Type, len(m.Payload))
	}
	// 長さが足りない
	if _, err := parseMessage(buf[:len(buf)-1], alignment); err == nil {
		t.Fatal("短い受信で失敗しない")
	}
}

func TestFirmware(t *testing.T) {
	payload := make([]byte, 500)
	for i := range payload {
		payload[i] = byte(i)
	}
	data := make([]byte, 12, 12+len(payload))
	binary.LittleEndian.PutUint32(data[4:], uint32(len(payload)))
	binary.LittleEndian.PutUint32(data[8:], 0x00200000)
	data = append(data, payload...)
	fw, err := ParseFirmware(data)
	if err != nil {
		t.Fatal(err)
	}
	msgs := fw.downloadMessages(fw.Start)
	if len(msgs) != 3 {
		t.Fatalf("%d 個（3 個のはず）", len(msgs))
	}
	var joined []byte
	for i, m := range msgs {
		pm, err := parseMessage(m, 0)
		if err != nil {
			t.Fatal(err)
		}
		if pm.Type != msgDataDownloadReq {
			t.Fatalf("type %d", pm.Type)
		}
		if addr := pm.u32(0); addr != 0x00200000+uint32(i*maxPayload) {
			t.Fatalf("%d 個目の番地 %#x", i, addr)
		}
		joined = append(joined, pm.Payload[4:]...)
	}
	if !bytes.Equal(joined, payload) {
		t.Fatal("つないだ中身が違う")
	}
	var sum uint32
	for i := 0; i < len(payload); i += 4 {
		sum += binary.LittleEndian.Uint32(payload[i:])
	}
	if fw.Sum() != sum {
		t.Fatalf("sum %#x（%#x のはず）", fw.Sum(), sum)
	}
	if _, err := ParseFirmware(data[:100]); err == nil {
		t.Fatal("長さの合わないファームで失敗しない")
	}
}

func TestVersion(t *testing.T) {
	p := []byte{0x02, 0x11, 1, 0, 0xff, 0, 0, 0, 0, 0, 8, 1, 0, 0}
	p = append(p, []byte("ROM\x00junk")...)
	v, err := parseVersion(p)
	if err != nil {
		t.Fatal(err)
	}
	if !v.ROM() || v.ChipModel != 0x1102 || v.Label != "ROM" || v.FWVersion() != 0x801 {
		t.Fatalf("%+v", v)
	}
	v.FirmwareID = ModeISDBTBDA
	v.SupportedProtocols = 1<<ModeISDBT | 1<<ModeISDBTBDA
	if !v.Supports(ModeISDBTBDA) || !v.Supports(ModeISDBT) || v.Supports(4) {
		t.Fatalf("Supports が違う: %+v", v)
	}
}

func TestStats(t *testing.T) {
	p := make([]byte, 4*17)
	put := func(i int, v uint32) { binary.LittleEndian.PutUint32(p[4*i:], v) }
	put(2, 1)
	put(3, 1)
	put(5, 18)
	put(6, uint32(0xffffffc4)) // -60
	put(9, 473142857)
	put(12, 1)
	put(15, 1)
	s, err := parseStats(p)
	if err != nil {
		t.Fatal(err)
	}
	if !s.RFLocked || !s.DemodLocked || s.SNR != 18 || s.RSSI != -60 || s.Frequency != 473142857 || s.ModemState != 1 || !s.Partial {
		t.Fatalf("%+v", s)
	}
}
