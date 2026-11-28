// SPDX-License-Identifier: MIT
// Copyright (c) 2026 waya0125

package siano

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/waya0125/reconeseg/internal/usbfs"
)

const (
	epIn  = 0x81
	epOut = 0x02
	// smsusb と同じく 1 転送 8 KiB（USB2_BUFFER_SIZE）を 10 個
	urbSize  = 0x2000
	urbCount = 10

	sendTimeoutMS = 1000
	replyTimeout  = 3 * time.Second
)

// Signal は機器から届いた受信の知らせ。
type Signal int32

const (
	SignalUnknown Signal = iota
	SignalDetected
	SignalLost
)

// Device は開いた Siano の機器。
type Device struct {
	USB       *usbfs.Device
	stream    *usbfs.Stream
	alignment int
	log       io.Writer
	version   Version

	replies chan Message
	ts      chan []byte
	pumped  chan struct{}

	signal  atomic.Int32
	tunedAt time.Time

	// Opt は Init の前に決める
	Opt Options

	// trace が true なら、送ったメッセージと受けた返事・知らせ（TS 以外）を log に書く
	trace bool

	mu sync.Mutex // 要求を 1 つずつにする

	// 数え（Close のあとで読む）
	BadMessages int // 読めなかった受信
	DroppedTS   int // TS の受け取りが遅れて捨てた数
	Others      int // 待っていない返事・知らせ
}

// Open は usbfs の機器ファイルを開き、受信を始める。ファームはまだ送らない（Init で送る）。
// trace なら、やり取りしたメッセージ（TS とファームの中身以外）を log に書く。
func Open(path string, log io.Writer, trace bool) (*Device, error) {
	maxp, err := usbfs.MaxPacketSize(path, epIn)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if maxp <= headerSize {
		return nil, fmt.Errorf("%s: IN の最大パケット長 %d が小さすぎる", path, maxp)
	}
	u, err := usbfs.Open(path)
	if err != nil {
		return nil, err
	}
	// smsusb がつながっていたら外す（ファームが /lib/firmware にあると smsusb が取ってしまう）
	if err := u.DisconnectDriver(0); err != nil {
		fmt.Fprintln(log, err)
	}
	if err := u.Claim(0); err != nil {
		u.Close()
		return nil, err
	}
	_ = u.ClearHalt(epIn)
	_ = u.ClearHalt(epOut)
	d := &Device{
		USB: u, alignment: maxp - headerSize, log: log, trace: trace,
		replies: make(chan Message, 64),
		ts:      make(chan []byte, 512),
		pumped:  make(chan struct{}),
	}
	d.stream, err = u.StartStream(epIn, urbCount, urbSize, 1024)
	if err != nil {
		u.Close()
		return nil, err
	}
	go d.pump()
	return d, nil
}

// pump は IN に届いたものを、TS と返事に分ける。
func (d *Device) pump() {
	defer close(d.pumped)
	defer close(d.ts)
	for chunk := range d.stream.Chunks {
		if len(chunk) == 0 {
			continue
		}
		m, err := parseMessage(chunk, d.alignment)
		if err != nil {
			d.BadMessages++
			continue
		}
		switch m.Type {
		case msgDVBTBDAData:
			select {
			case d.ts <- m.Payload:
			default:
				d.DroppedTS++
			}
			continue
		case msgSignalDetectedInd:
			d.signal.Store(int32(SignalDetected))
		case msgNoSignalInd:
			d.signal.Store(int32(SignalLost))
		}
		if d.trace {
			fmt.Fprintf(d.log, "siano: rx %d (%d bytes)\n", m.Type, len(m.Payload))
		}
		select {
		case d.replies <- m:
		default:
			d.Others++
		}
	}
}

// TS は、受けた TS の中身（MSG_SMS_DVBT_BDA_DATA の中身）を流す。機器が止まると閉じる。
func (d *Device) TS() <-chan []byte { return d.ts }

// Signal は最後に届いた受信の知らせ。
func (d *Device) Signal() Signal { return Signal(d.signal.Load()) }

// Version は Init で読んだ版。
func (d *Device) Version() Version { return d.version }

// request は msg を送り、want の返事を待つ。
func (d *Device) request(msg []byte, want uint16, timeout time.Duration) (Message, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	// 前の要求の遅れた返事を捨てる
	for drained := false; !drained; {
		select {
		case <-d.replies:
		default:
			drained = true
		}
	}
	d.traceTx(msg)
	if _, err := d.USB.Bulk(epOut, msg, sendTimeoutMS); err != nil {
		return Message{}, err
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for {
		select {
		case m := <-d.replies:
			if m.Type == want {
				return m, nil
			}
			d.Others++
		case <-d.pumped:
			return Message{}, errors.New("機器からの受信が止まった（抜かれた？）")
		case <-timer.C:
			return Message{}, fmt.Errorf("返事 %d が %v のうちに来ない", want, timeout)
		}
	}
}

// send は返事を待たずに送る。
func (d *Device) send(msg []byte) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.traceTx(msg)
	_, err := d.USB.Bulk(epOut, msg, sendTimeoutMS)
	return err
}

func (d *Device) traceTx(msg []byte) {
	if d.trace && len(msg) >= headerSize && binary.LittleEndian.Uint16(msg) != msgDataDownloadReq {
		fmt.Fprintf(d.log, "siano: tx %d % x\n", binary.LittleEndian.Uint16(msg), msg[headerSize:])
	}
}

// ReadVersion は MSG_SMS_GET_VERSION_EX_REQ で版を読む。
func (d *Device) ReadVersion() (Version, error) {
	m, err := d.request(encode(msgGetVersionExReq, 0), msgGetVersionExRes, replyTimeout)
	if err != nil {
		return Version{}, err
	}
	return parseVersion(m.Payload)
}

// Init は、ファームが無ければ fw を送り、ISDB-T（BDA）のモードにする。
// fw は、ファームがもう動いているときは使わない（nil でもよい）。
func (d *Device) Init(fw func() (*Firmware, error)) error {
	v, err := d.ReadVersion()
	if err != nil {
		// 眠りから戻る途中などで 1 回目は返らないことがある（smscore と同じく 1 回だけやり直す）
		time.Sleep(time.Second)
		if v, err = d.ReadVersion(); err != nil {
			return fmt.Errorf("版を読めない: %w", err)
		}
	}
	fmt.Fprintf(d.log, "siano: %v\n", v)
	if v.ROM() {
		f, err := fw()
		if err != nil {
			return err
		}
		if err := d.download(f); err != nil {
			return fmt.Errorf("ファームを送れない: %w", err)
		}
		if v, err = d.ReadVersion(); err != nil {
			return fmt.Errorf("ファームを送ったあと版を読めない: %w", err)
		}
		fmt.Fprintf(d.log, "siano: %v\n", v)
		if v.ROM() {
			return errors.New("ファームを送ったが動き出さない")
		}
	}
	if strings.Contains(v.Label, "AES") {
		fmt.Fprintln(d.log, "siano: 付属 CD のファーム（AES）が動いている。このファームは選局・復調はできても TS を出さない。機器を抜き差しして、sms1xxx-hcw-55xxx-isdbt-02.fw を渡す")
	}
	if !v.Supports(ModeISDBTBDA) && !v.Supports(ModeISDBT) {
		return fmt.Errorf("ISDB-T ではないファーム（モード %d）が動いている。機器を抜き差ししてやり直す", v.FirmwareID)
	}
	d.version = v
	mode := ModeISDBTBDA
	if !v.Supports(ModeISDBTBDA) {
		mode = ModeISDBT
	}
	if d.Opt.Mode != 0 {
		mode = d.Opt.Mode
	}
	if _, err := d.request(encode(msgInitDeviceReq, 0, uint32(mode)), msgInitDeviceRes, replyTimeout); err != nil {
		return fmt.Errorf("モード %d にできない: %w", mode, err)
	}
	return nil
}

// download はファームを送って動かす（smscore_load_firmware_family2 の、ROM から始めるときと同じ）。
// 動いているファームの入れ替え（SW_RELOAD）は、実機で試すと機器が応答しなくなったので使わない。
func (d *Device) download(fw *Firmware) error {
	fmt.Fprintf(d.log, "siano: firmware %d bytes to %#x\n", fw.Length, fw.Start)
	for i, msg := range fw.downloadMessages(fw.Start) {
		if _, err := d.request(msg, msgDataDownloadRes, replyTimeout); err != nil {
			return fmt.Errorf("%d 個目: %w", i, err)
		}
	}
	m, err := d.request(encode(msgDataValidityReq, 0, fw.Start, fw.Length, 0), msgDataValidityRes, replyTimeout)
	if err != nil {
		return err
	}
	if got, want := m.u32(0), fw.Sum(); got != want {
		// smscore も確かめるだけで止めない。記録だけ残す
		fmt.Fprintf(d.log, "siano: firmware checksum %#x (expected %#x)\n", got, want)
	}
	// 入口・優先度 6・スタック 0x200・引数 0・タスク 4（smscore と同じ）
	if _, err := d.request(encode(msgSWDownloadTriggerRq, 0, fw.Start, 6, 0x200, 0, 4), msgSWDownloadTriggerRs, replyTimeout); err != nil {
		return err
	}
	time.Sleep(400 * time.Millisecond)
	return nil
}

// Options は、手順を調べるために既定から変えられる値（ふつうは零値のまま）。
type Options struct {
	Mode       int    // INIT_DEVICE で選ぶモード。0 なら ISDB-T BDA（受けられなければ ISDB-T）
	Bandwidth  int    // ISDBT_TUNE の帯域。-1 なら 1 セグメント（4）
	Crystal    uint32 // ISDBT_TUNE の水晶。0 なら 12 MHz
	Segment    uint32 // ISDBT_TUNE のセグメント番号
	SourceZero bool   // BDA の制御の番号（201）ではなく 0 から送る
	StatsEx    int    // 1 なら GET_STATISTICS_EX だけ、-1 なら GET_STATISTICS だけ、0 なら EX を先に試す
	TSE        bool   // TS を流す前に TSE_ENABLE を送る
}

func (d *Device) src() uint8 {
	if d.Opt.SourceZero {
		return 0
	}
	return bdaControlMsgID
}

// staleTS は、選局のあと TS を捨てる長さ。選局の前にチップや USB に残っていた、
// 前のチャンネルの TS が数パケット混ざるのを避ける（実機で 19ch→25ch のとき先頭 10 パケット以内に出た）。
const staleTS = 300 * time.Millisecond

// FlushTS は、選局から staleTS たつのを待ってから、それまでに届いていた TS を捨てる。
func (d *Device) FlushTS() {
	if wait := staleTS - time.Since(d.tunedAt); wait > 0 {
		time.Sleep(wait)
	}
	for {
		select {
		case _, ok := <-d.ts:
			if !ok {
				return
			}
		default:
			return
		}
	}
}

// Tune は ISDB-T の 1 セグメントを、frequency（Hz、チャンネルの中心）で選ぶ。
func (d *Device) Tune(frequency uint32) error {
	d.signal.Store(int32(SignalUnknown))
	bw, crystal := uint32(bwISDBT1Seg), uint32(crystalHz)
	if d.Opt.Bandwidth >= 0 {
		bw = uint32(d.Opt.Bandwidth)
	}
	if d.Opt.Crystal != 0 {
		crystal = d.Opt.Crystal
	}
	msg := encode(msgISDBTTuneReq, d.src(), frequency, bw, crystal, d.Opt.Segment)
	if _, err := d.request(msg, msgISDBTTuneRes, replyTimeout); err != nil {
		return fmt.Errorf("%d Hz を選べない: %w", frequency, err)
	}
	d.tunedAt = time.Now()
	return nil
}

// AddPID は TS で通す PID を足す（0x2000 は全部）。
// Windows の smsbda.sys と同じく返事は待たない（実機の ISDB-T のファームは ADD_PID_FILTER_RES を返さなかった）。
func (d *Device) AddPID(pid uint16) error {
	if err := d.send(encode(msgAddPIDFilterReq, d.src(), uint32(pid))); err != nil {
		return fmt.Errorf("PID %#x を足せない: %w", pid, err)
	}
	return nil
}

// RemovePID は AddPID で足した PID を外す（返事は待たない）。
func (d *Device) RemovePID(pid uint16) error {
	return d.send(encode(msgRemovePIDFilterReq, d.src(), uint32(pid)))
}

// Stats は受信の状態を読む。
// 既定では GET_STATISTICS_EX を先に試す（ROM の版が 0x800 未満でも、ISDB-T のファームはこちらに正しく答える。
// GET_STATISTICS の返事は RF 以外がほぼ 0 だった）。返事が来なければ GET_STATISTICS に落とす。
func (d *Device) Stats() (Stats, error) {
	if d.Opt.StatsEx >= 0 {
		m, err := d.request(encode(msgGetStatisticsExReq, d.src()), msgGetStatisticsExRes, time.Second)
		if err == nil {
			// 頭の 4 バイトは要求の結果
			if len(m.Payload) < 4 {
				return Stats{}, errors.New("統計の返事が短すぎる")
			}
			return parseStats(m.Payload[4:])
		}
		if d.Opt.StatsEx > 0 {
			return Stats{}, err
		}
	}
	m, err := d.request(encode(msgGetStatisticsReq, d.src()), msgGetStatisticsRes, replyTimeout)
	if err != nil {
		return Stats{}, err
	}
	return parseStats(m.Payload)
}

// EnableTS は MSG_SMS_TSE_ENABLE_REQ（中身なし）を送る。Windows の smsbda.sys が送っているもので、
// Linux の smsdvb は送らない。返事が来なくても失敗にはしない。
func (d *Device) EnableTS() error {
	m, err := d.request(encode(msgTSEEnableReq, d.src()), msgTSEEnableRes, time.Second)
	if err != nil {
		return err
	}
	if r := m.u32(0); r != 0 {
		return fmt.Errorf("TSE_ENABLE の返事 %#x", r)
	}
	return nil
}

// Close は受信を止めて機器を閉じる。
func (d *Device) Close() error {
	d.stream.Stop()
	<-d.pumped
	if d.stream.Dropped > 0 || d.stream.Errors > 0 {
		fmt.Fprintf(d.log, "USB: dropped %d chunks, %d failed transfers (last: %v)\n",
			d.stream.Dropped, d.stream.Errors, d.stream.LastError)
	}
	return d.USB.Close()
}
