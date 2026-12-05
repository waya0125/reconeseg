// SPDX-License-Identifier: MIT
// Copyright (c) 2026 waya0125

// Package gvsc400 は I-O DATA GV-SC400（04bb:0525）を usbfs 経由の SCSI BOT（0xC0）で動かす。
//
// Interface 0（GV-SC400 Oneseg）の High-Speed wMaxPacketSize=64 仕様違反による xHCI 打ち切りを
// 回避するため、Interface 0 のみ usb-storage から切り離し、512 バイト以上のバッファで 64 バイト単位に
// 分割受信する。TS は internal/iodata で DES-ECB 復号（bswap32=true）する。
package gvsc400

import (
	"crypto/cipher"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"sync"
	"syscall"
	"time"

	"github.com/waya0125/reconeseg/internal/iodata"
	"github.com/waya0125/reconeseg/internal/usbfs"
)

const (
	epOut = 0x01
	epIn  = 0x82
	iface = 0

	timeoutMS = 2000
	tsChunk   = 3008 // 188 * 16
)

// Bus は BOT 転送に必要な USB 操作（試験では偽物に替える）。
type Bus interface {
	Bulk(endpoint uint8, data []byte, timeoutMS uint32) (int, error)
	ClearHalt(endpoint uint8) error
	Reset() error
}

// Signal は GV-SC400 の受信状態。
type Signal struct {
	LockState byte
	Level     byte
	Quality   [8]byte
}

// Locked は lock_state == 0x0a かどうかを返す。
func (s Signal) Locked() bool { return s.LockState == 0x0a }

// Ctrl は SCSI BOT（0xC0）のやり取りを受け持つ。
type Ctrl struct {
	Bus   Bus
	Sleep func(time.Duration)
	tag   uint32
}

func (c *Ctrl) sleep(d time.Duration) {
	if c.Sleep != nil {
		c.Sleep(d)
		return
	}
	time.Sleep(d)
}

func (c *Ctrl) drainIn() {
	var tmp [512]byte
	for i := 0; i < 8; i++ {
		n, err := c.Bus.Bulk(epIn, tmp[:], 100)
		if err != nil || n <= 0 {
			break
		}
	}
}

func (c *Ctrl) botC0(sub, cdb2, cdb3 byte, extra []byte, readLen int) (data []byte, status byte, err error) {
	c.tag++
	tag := c.tag

	var cbw [31]byte
	copy(cbw[0:4], "USBC")
	binary.LittleEndian.PutUint32(cbw[4:8], tag)
	binary.LittleEndian.PutUint32(cbw[8:12], uint32(readLen))
	if readLen > 0 {
		cbw[12] = 0x80
	}
	cbw[14] = 16
	cbw[15] = 0xc0
	cbw[16] = sub
	cbw[17] = cdb2
	cbw[18] = cdb3
	if len(extra) > 0 {
		n := len(extra)
		if n > 12 {
			n = 12
		}
		copy(cbw[19:19+n], extra[:n])
	}

	if _, err := c.Bus.Bulk(epOut, cbw[:], timeoutMS); err != nil {
		return nil, 0, fmt.Errorf("gvsc400: CBW 送信(sub=%#02x): %w", sub, err)
	}

	if readLen > 0 {
		data = make([]byte, 0, readLen)
		var pkt [512]byte
		for len(data) < readLen {
			n, err := c.Bus.Bulk(epIn, pkt[:], timeoutMS)
			if err != nil {
				if errors.Is(err, syscall.EPIPE) {
					_ = c.Bus.ClearHalt(epIn)
					break
				}
				return nil, 0, fmt.Errorf("gvsc400: DATA 受信(sub=%#02x): %w", sub, err)
			}
			if n <= 0 {
				break
			}
			rem := readLen - len(data)
			if n > rem {
				n = rem
			}
			data = append(data, pkt[:n]...)
			if n < 64 {
				break
			}
		}
	}

	var csw [512]byte
	cn, err := c.Bus.Bulk(epIn, csw[:], timeoutMS)
	if err != nil && errors.Is(err, syscall.EPIPE) {
		_ = c.Bus.ClearHalt(epIn)
		cn, err = c.Bus.Bulk(epIn, csw[:], timeoutMS)
	}
	if err != nil {
		return nil, 0, fmt.Errorf("gvsc400: CSW 受信(sub=%#02x): %w", sub, err)
	}
	if cn != 13 || string(csw[0:4]) != "USBS" {
		return nil, 0, fmt.Errorf("gvsc400: 不正な CSW (len=%d)", cn)
	}
	if gotTag := binary.LittleEndian.Uint32(csw[4:8]); gotTag != tag {
		return nil, 0, fmt.Errorf("gvsc400: CSW tag 不一致 (%d != %d)", gotTag, tag)
	}
	return data, csw[12], nil
}

// GetVersion は 0x00 でファームウェア文字列を読む（初回失敗時は USB リセットして再試行）。
func (c *Ctrl) GetVersion() (string, error) {
	data, st, err := c.botC0(0x00, 0, 0, nil, 8)
	if err != nil {
		_ = c.Bus.Reset()
		c.sleep(300 * time.Millisecond)
		c.drainIn()
		data, st, err = c.botC0(0x00, 0, 0, nil, 8)
		if err != nil {
			return "", err
		}
	}
	if st != 0 {
		return "", fmt.Errorf("gvsc400: 0x00 status=%d", st)
	}
	return string(data), nil
}

// Authenticate は 0x50 → DES → 0x27 → 0x21 → 0x22 → 0x20 の鍵交換を行う。
func (c *Ctrl) Authenticate(sessionStdKey [8]byte) (cipher.Block, error) {
	if _, err := c.GetVersion(); err != nil {
		return nil, err
	}
	chal, st, err := c.botC0(0x50, 0, 0, nil, 4)
	if err != nil || st != 0 || len(chal) != 4 {
		return nil, fmt.Errorf("gvsc400: 0x50 失敗 (st=%d len=%d): %w", st, len(chal), err)
	}
	_, resp := iodata.DeriveAuthResponseBytes(chal, false, sessionStdKey)
	if _, st, err := c.botC0(0x27, 0, 0, resp[:], 0); err != nil || st != 0 {
		return nil, fmt.Errorf("gvsc400: 0x27 失敗 (st=%d): %w", st, err)
	}
	for _, sub := range []byte{0x21, 0x22, 0x20} {
		if _, st, err := c.botC0(sub, 0, 0, nil, 0); err != nil || st != 0 {
			return nil, fmt.Errorf("gvsc400: 認証確定(%#02x) 失敗 (st=%d): %w", sub, st, err)
		}
	}
	return iodata.NewSessionCipher(sessionStdKey)
}

// Tune は UHF チャンネル（13〜62）を選局する。
func (c *Ctrl) Tune(ch int) error {
	if ch < 13 || ch > 62 {
		return fmt.Errorf("gvsc400: チャンネル %d は選べない（13〜62）", ch)
	}
	if _, st, err := c.botC0(0x23, 0, byte(ch), nil, 0); err != nil || st != 0 {
		return fmt.Errorf("gvsc400: 0x23 選局失敗 (st=%d): %w", st, err)
	}
	if _, st, err := c.botC0(0x20, 0, 0, nil, 0); err != nil || st != 0 {
		return fmt.Errorf("gvsc400: 0x20 反映失敗 (st=%d): %w", st, err)
	}
	return nil
}

// GetSignal は 0x01 / 0x02 / 0x03 でロック状態・受信レベル・品質を読む。
func (c *Ctrl) GetSignal() (Signal, error) {
	var sig Signal
	b, _, err := c.botC0(0x01, 0, 0, nil, 2)
	if err != nil {
		return sig, err
	}
	if len(b) >= 1 {
		sig.LockState = b[0]
	}
	b, _, err = c.botC0(0x02, 0, 0, nil, 2)
	if err != nil {
		return sig, err
	}
	if len(b) >= 1 {
		sig.Level = b[0]
	} else {
		sig.Level = 0xff
	}
	b, _, err = c.botC0(0x03, 0, 0, nil, 8)
	if err != nil {
		return sig, err
	}
	copy(sig.Quality[:], b)
	return sig, nil
}

// ReadRawTS は 0x53 で最大 3008 バイトの生暗号化 TS を読む。
func (c *Ctrl) ReadRawTS() ([]byte, bool, error) {
	data, st, err := c.botC0(0x53, 0, 0, nil, tsChunk)
	if err != nil {
		return nil, false, err
	}
	if st != 0 || len(data) < 188 {
		return nil, false, nil
	}
	return data, true, nil
}

// StopTuner は 0x42(cdb3=1) でチューナーを停止する。
func (c *Ctrl) StopTuner() {
	_, _, _ = c.botC0(0x42, 0, 1, nil, 0)
}

// Device は開いた GV-SC400。
type Device struct {
	Ctrl
	USB      *usbfs.Device
	cipher   cipher.Block
	detached bool
	mu       sync.Mutex
	stopCh   chan struct{}
	tsCh     chan []byte
	wg       sync.WaitGroup
	log      io.Writer
}

// Open は Interface 0 を切り離して開き、鍵交換まで完了させる。
func Open(path string, log io.Writer) (*Device, error) {
	u, err := usbfs.Open(path)
	if err != nil {
		return nil, err
	}
	if err := u.DisconnectDriver(iface); err != nil {
		u.Close()
		return nil, err
	}
	if err := u.Claim(iface); err != nil {
		_ = u.ConnectDriver(iface)
		u.Close()
		return nil, err
	}
	d := &Device{Ctrl: Ctrl{Bus: u}, USB: u, detached: true, log: log}
	d.drainIn()
	blk, err := d.Authenticate(iodata.DefaultSessionStdKey)
	if err != nil {
		d.Close()
		return nil, fmt.Errorf("%s: 認証できない: %w", path, err)
	}
	d.cipher = blk
	return d, nil
}

// StartTS は 0x53 をポーリングして復号済み TS を TS() へ流す。
func (d *Device) StartTS() {
	if d.tsCh != nil {
		return
	}
	d.stopCh = make(chan struct{})
	d.tsCh = make(chan []byte, 256)
	d.wg.Add(1)
	go d.readLoop()
}

func (d *Device) readLoop() {
	defer d.wg.Done()
	defer close(d.tsCh)

	for {
		select {
		case <-d.stopCh:
			return
		default:
		}

		d.mu.Lock()
		raw, ok, err := d.ReadRawTS()
		d.mu.Unlock()
		if err != nil {
			fmt.Fprintf(d.log, "gvsc400: TS 読み出し失敗: %v\n", err)
			return
		}
		if !ok {
			time.Sleep(15 * time.Millisecond)
			continue
		}

		out := make([]byte, 0, len(raw))
		for off := 0; off+188 <= len(raw); off += 188 {
			if raw[off+3] != 0x47 {
				continue
			}
			var dec [188]byte
			iodata.DecryptTSPacket(dec[:], raw[off:off+188], d.cipher, true)
			out = append(out, dec[:]...)
		}
		if len(out) > 0 {
			select {
			case d.tsCh <- out:
			case <-d.stopCh:
				return
			}
		}
	}
}

// Signal はロック中の受信状態を返す。
func (d *Device) Signal() (Signal, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.GetSignal()
}

// TS は復号済みの TS を流す。
func (d *Device) TS() <-chan []byte {
	return d.tsCh
}

// Close は受信を止め、0x42(1) で停止したあと Interface 0 を usb-storage へ戻して閉じる。
func (d *Device) Close() error {
	if d.stopCh != nil {
		close(d.stopCh)
		d.wg.Wait()
		d.stopCh = nil
	}
	d.mu.Lock()
	d.StopTuner()
	d.mu.Unlock()
	err := d.USB.Close()
	if d.detached {
		// Close 内で ReleaseInterface 済みのため再オープンせず終了（カーネル再接続は必要に応じて udev 側）
		d.detached = false
	}
	return err
}
