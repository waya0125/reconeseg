// SPDX-License-Identifier: MIT
// Copyright (c) 2026 waya0125

// Package gvsc200 は I-O DATA GV-SC200（04bb:051d）を usbfs で動かす。
//
// EP 0x01（OUT）/ 0x82（IN）で認証（0x50 → 0x51）と I2C 制御を行い、
// EP 0x84（IN）から受けた暗号化 TS を internal/iodata で DES-ECB 復号する。
// GV-SC200 の 0x51 は USB 通電後の初回のみ鍵を保持する仕様のため、固定セッション鍵を使う。
package gvsc200

import (
	"crypto/cipher"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/waya0125/reconeseg/internal/iodata"
	"github.com/waya0125/reconeseg/internal/usbfs"
)

const (
	epCmd   = 0x01 // 命令
	epReply = 0x82 // 読み出しの返事
	epTS    = 0x84 // 暗号化 TS

	addrDemod = 0x77
	addrTuner = 0x60

	// アプリは 3008 バイト（188×16）ずつ読んでいる
	tsChunk = 3008
	tsURBs  = 16

	timeoutMS = 1000
)

// RegLock は復調の状態、RegLevel は受信の強さ（AGC）。
const (
	RegLock  = 0x32
	RegLevel = 0x36
)

// demodInit は復調の初期化の 26 組（レジスタ, 値）。55 バイトの 1 回の書き込みで送る。
var demodInit = [][2]byte{
	{0x04, 0x08}, {0x05, 0x01}, {0x06, 0x70}, {0x08, 0x2d}, {0x09, 0x12}, {0x14, 0x22},
	{0x15, 0xf8}, {0x19, 0xbb}, {0x40, 0x0f}, {0x43, 0xf8}, {0x47, 0x58}, {0x4d, 0x0c},
	{0xa1, 0x40}, {0xa5, 0x4c}, {0xac, 0x01}, {0xad, 0x80}, {0xae, 0x43}, {0xaf, 0x03},
	{0xb0, 0x22}, {0xb9, 0xd9}, {0xbd, 0xe9}, {0xbe, 0xe0}, {0xc0, 0x1c}, {0xc4, 0x20},
	{0xc5, 0x04}, {0xca, 0x33},
}

// tunerInit はチューナーの reg 0〜7 の初期値（reg 6・7 は 13ch の分周）。
var tunerInit = []byte{0x10, 0x01, 0xd9, 0x17, 0x09, 0x38, 0x33, 0xd0}

// Bus は機器とのバルク転送（試験では偽物に替える）。
type Bus interface {
	Bulk(endpoint uint8, data []byte, timeoutMS uint32) (int, error)
}

// Ctrl は命令のやり取りだけを受け持つ（TS は扱わない）。
type Ctrl struct {
	Bus   Bus
	Sleep func(time.Duration)
}

func (c *Ctrl) sleep(d time.Duration) {
	if c.Sleep != nil {
		c.Sleep(d)
		return
	}
	time.Sleep(d)
}

func (c *Ctrl) write(cmd []byte) error {
	n, err := c.Bus.Bulk(epCmd, cmd, timeoutMS)
	if err != nil {
		return err
	}
	if n != len(cmd) {
		return fmt.Errorf("gvsc200: 命令 % x が %d バイトしか送れない", cmd, n)
	}
	return nil
}

// Authenticate は命令 0x50 で 4 バイトの USB-ID（ビッグエンディアン）を読み、
// internal/iodata で導出した暗号化セッション鍵を命令 0x51 で送る。
func (c *Ctrl) Authenticate(sessionStdKey [8]byte) (cipher.Block, error) {
	if err := c.write([]byte{0x50}); err != nil {
		return nil, err
	}
	buf := make([]byte, 64)
	n, err := c.Bus.Bulk(epReply, buf, timeoutMS)
	if err != nil {
		return nil, err
	}
	if n < 4 {
		return nil, fmt.Errorf("gvsc200: 命令 0x50 の返事が短い（%d バイト）", n)
	}
	_, resp := iodata.DeriveAuthResponseBytes(buf[:4], true, sessionStdKey)
	cmd51 := make([]byte, 9)
	cmd51[0] = 0x51
	copy(cmd51[1:], resp[:])
	if err := c.write(cmd51); err != nil {
		return nil, err
	}
	return iodata.NewSessionCipher(sessionStdKey)
}

// WriteDemod は復調のレジスタに書く: 12 77 02 RR VV。
func (c *Ctrl) WriteDemod(reg, val byte) error {
	return c.write([]byte{0x12, addrDemod, 0x02, reg, val})
}

// WriteTuner は復調を通してチューナーのレジスタに書く: 13 77 60 04 02 01 RR VV。
func (c *Ctrl) WriteTuner(reg, val byte) error {
	return c.write([]byte{0x13, addrDemod, addrTuner, 0x04, 0x02, 0x01, reg, val})
}

// ReadDemod は復調のレジスタを読む: 10 77 01 RR を送り、1 バイト受ける。
func (c *Ctrl) ReadDemod(reg byte) (byte, error) {
	if err := c.write([]byte{0x10, addrDemod, 0x01, reg}); err != nil {
		return 0, err
	}
	buf := make([]byte, 64)
	n, err := c.Bus.Bulk(epReply, buf, timeoutMS)
	if err != nil {
		return 0, err
	}
	if n < 1 {
		return 0, fmt.Errorf("gvsc200: reg %#02x の返事が空", reg)
	}
	return buf[0], nil
}

// Init は復調とチューナーを初期化する（アプリの 0x549670 と同じ並び）。
func (c *Ctrl) Init() error {
	if err := c.WriteDemod(0x01, 0x01); err != nil {
		return err
	}
	if err := c.WriteDemod(0x02, 0x02); err != nil {
		return err
	}
	block := []byte{0x12, addrDemod, byte(len(demodInit) * 2)}
	for _, p := range demodInit {
		block = append(block, p[0], p[1])
	}
	if err := c.write(block); err != nil {
		return err
	}
	if err := c.WriteDemod(0x01, 0x02); err != nil {
		return err
	}
	c.sleep(5 * time.Millisecond)
	for reg, val := range tunerInit {
		if err := c.WriteTuner(byte(reg), val); err != nil {
			return err
		}
	}
	return nil
}

// Divider はチャンネルの分周の値（チューナーの reg 6・7）。13ch が 13264、1ch ごとに 168。
func Divider(ch int) uint16 {
	return uint16(13264 + 168*(ch-13))
}

// Tune は UHF のチャンネルを選ぶ。
func (c *Ctrl) Tune(ch int) error {
	if ch < 13 || ch > 62 {
		return fmt.Errorf("gvsc200: チャンネル %d は選べない（13〜62）", ch)
	}
	n := Divider(ch)
	if err := c.WriteTuner(0x06, byte(n>>8)); err != nil {
		return err
	}
	if err := c.WriteTuner(0x07, byte(n)); err != nil {
		return err
	}
	c.sleep(10 * time.Millisecond)
	return c.WriteDemod(0x01, 0x02)
}

// Locked は reg 0x32 の値が復調のロックを表すか（0x0a がロック）。
func Locked(v byte) bool { return v == 0x0a }

// Device は開いた GV-SC200。
type Device struct {
	Ctrl
	USB    *usbfs.Device
	cipher cipher.Block
	stream *usbfs.Stream
	tsCh   chan []byte
	wg     sync.WaitGroup
	log    io.Writer
}

// Open は機器を開いて認証・初期化する。TS は StartTS で受け始める。
func Open(path string, log io.Writer) (*Device, error) {
	u, err := usbfs.Open(path)
	if err != nil {
		return nil, err
	}
	if err := u.DisconnectDriver(0); err != nil {
		fmt.Fprintln(log, err)
	}
	if err := u.Claim(0); err != nil {
		u.Close()
		return nil, err
	}
	for _, ep := range []uint8{epCmd, epReply, epTS} {
		_ = u.ClearHalt(ep)
	}
	d := &Device{Ctrl: Ctrl{Bus: u}, USB: u, log: log}
	blk, err := d.Authenticate(iodata.DefaultSessionStdKey)
	if err != nil {
		u.Close()
		return nil, fmt.Errorf("%s: 認証できない: %w", path, err)
	}
	d.cipher = blk
	if err := d.Init(); err != nil {
		u.Close()
		return nil, fmt.Errorf("%s: 初期化できない: %w", path, err)
	}
	return d, nil
}

// StartTS は EP 0x84 から暗号化 TS を受信し、188 バイト単位で復号して TS() へ流す。
func (d *Device) StartTS() error {
	if d.stream != nil {
		return nil
	}
	s, err := d.USB.StartStream(epTS, tsURBs, tsChunk, 1024)
	if err != nil {
		return err
	}
	d.stream = s
	d.tsCh = make(chan []byte, 256)
	d.wg.Add(1)
	go d.decryptLoop()
	return nil
}

func (d *Device) decryptLoop() {
	defer d.wg.Done()
	defer close(d.tsCh)

	var rest []byte
	for chunk := range d.stream.Chunks {
		buf := append(rest, chunk...)
		rest = nil
		out := make([]byte, 0, len(buf))
		i := 0
		for i+188 <= len(buf) {
			if buf[i] != 0x47 {
				i++
				continue
			}
			if i+188 < len(buf) && buf[i+188] != 0x47 {
				i++
				continue
			}
			var dec [188]byte
			iodata.DecryptTSPacket(dec[:], buf[i:i+188], d.cipher, false)
			out = append(out, dec[:]...)
			i += 188
		}
		if i < len(buf) {
			rest = append([]byte(nil), buf[i:]...)
		}
		if len(out) > 0 {
			d.tsCh <- out
		}
	}
}

// TS は復号済みの TS を流す。StartTS の前は nil。
func (d *Device) TS() <-chan []byte {
	return d.tsCh
}

// Close は受信を止めて閉じる。
func (d *Device) Close() error {
	var errs []error
	if d.stream != nil {
		d.stream.Stop()
		d.wg.Wait()
		if d.stream.Dropped > 0 || d.stream.Errors > 0 {
			fmt.Fprintf(d.log, "USB: dropped %d chunks, %d failed transfers (last: %v)\n",
				d.stream.Dropped, d.stream.Errors, d.stream.LastError)
		}
	}
	_ = d.WriteDemod(0x01, 0x01)
	errs = append(errs, d.USB.Close())
	return errors.Join(errs...)
}
