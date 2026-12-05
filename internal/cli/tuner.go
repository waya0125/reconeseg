// SPDX-License-Identifier: MIT
// Copyright (c) 2026 waya0125

package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/waya0125/reconeseg/internal/gvsc200"
	"github.com/waya0125/reconeseg/internal/gvsc400"
	"github.com/waya0125/reconeseg/internal/siano"
	"github.com/waya0125/reconeseg/internal/uot100"
	"github.com/waya0125/reconeseg/internal/usbfs"
)

// tuner は 1 台のワンセグチューナー。機種ごとの違いは制御だけで、出るのはどれもスクランブルの無い TS。
type tuner interface {
	Path() string
	Tune(ch int, o *options, log io.Writer) error
	// StartTS は、選局して復調を待ったあと、TS を流し始める（Siano では PID フィルターを足す）
	StartTS(o *options, log io.Writer)
	// Signal は受信の状態を 1 行で返す。locked は復調が固まったか
	Signal() (text string, locked bool, err error)
	TS() <-chan []byte
	Close() error
}

type model struct {
	name string
	id   usbfs.ID
	// open が nil の機種は、見つけても使えない（制御の手順を調べている途中）
	open func(path string, o *options, log io.Writer) (tuner, error)
	// blocked は使えない理由（空なら「調べている途中」）
	blocked string
}

func (m model) unusable() string {
	if m.blocked != "" {
		return m.blocked
	}
	return "まだ使えない（制御の手順を調べている途中）"
}

var models = []model{
	{name: "KEIAN KDK-ONESEG-MINI/U2（Siano Nova B）", id: usbfs.ID{Vendor: 0x187f, Product: 0x0201}, open: openSiano},
	// UOT-100 は、2026-11-28 時点で初期化・選局までは実機で通るが、復調のロックと TS はまだ確かめていない
	{name: "ヒロ・コーポレーション UOT-100（SEAGRAND）", id: usbfs.ID{Vendor: 0x10c4, Product: 0x2030}, open: openUOT100},
	{name: "I-O DATA GV-SC200（SEGCLIP）", id: usbfs.ID{Vendor: 0x04bb, Product: 0x051d}, open: openGVSC200},
	{name: "I-O DATA GV-SC400（SEGCLIP）", id: usbfs.ID{Vendor: 0x04bb, Product: 0x0525}, open: openGVSC400},
}

type found struct {
	path  string
	model model
}

func findAll() ([]found, error) {
	var all []found
	for _, m := range models {
		paths, err := usbfs.Find(m.id)
		if err != nil {
			return nil, err
		}
		for _, p := range paths {
			all = append(all, found{p, m})
		}
	}
	return all, nil
}

func modelOf(path string) (model, error) {
	id, err := usbfs.ReadID(path)
	if err != nil {
		return model{}, err
	}
	for _, m := range models {
		if m.id == id {
			return m, nil
		}
	}
	return model{}, fmt.Errorf("%s（%s）は対応機種ではない", path, id)
}

func openTuner(o *options, log io.Writer) (tuner, error) {
	if o.device != "" {
		m, err := modelOf(o.device)
		if err != nil {
			return nil, err
		}
		if m.open == nil {
			return nil, fmt.Errorf("%s は%s", m.name, m.unusable())
		}
		return m.open(o.device, o, log)
	}
	all, err := findAll()
	if err != nil {
		return nil, err
	}
	if len(all) == 0 {
		return nil, errors.New("対応機種が見つからない（挿さっているか・udev で書き込めるか確かめる）")
	}
	if o.index >= 0 {
		if o.index >= len(all) {
			return nil, fmt.Errorf("--index %d の機器が無い（見つけたのは %d 台）", o.index, len(all))
		}
		f := all[o.index]
		if f.model.open == nil {
			return nil, fmt.Errorf("%s（%s）は%s", f.path, f.model.name, f.model.unusable())
		}
		return f.model.open(f.path, o, log)
	}
	var errs []error
	for _, f := range all {
		if f.model.open == nil {
			errs = append(errs, fmt.Errorf("%s（%s）は%s", f.path, f.model.name, f.model.unusable()))
			continue
		}
		t, err := f.model.open(f.path, o, log)
		if err == nil {
			return t, nil
		}
		// ほかのプロセスが使っている機器は飛ばす
		errs = append(errs, err)
		if !errors.Is(err, syscall.EBUSY) {
			fmt.Fprintln(log, err)
		}
	}
	return nil, fmt.Errorf("空いている機器が無い: %w", errors.Join(errs...))
}

// sianoTuner は Siano の SMS1xxx を使う機種。
type sianoTuner struct {
	dev  *siano.Device
	pids []uint16
}

func firmwarePaths(o *options) []string {
	if o.firmware != "" {
		return []string{o.firmware}
	}
	var paths []string
	if env := os.Getenv("RECONESEG_FIRMWARE"); env != "" {
		paths = append(paths, env)
	}
	return append(paths,
		filepath.Join("/usr/local/lib/reconeseg", siano.FirmwareName),
		filepath.Join("/lib/firmware", siano.FirmwareName),
	)
}

func openSiano(path string, o *options, log io.Writer) (tuner, error) {
	dev, err := siano.Open(path, log, o.trace)
	if err != nil {
		return nil, err
	}
	dev.Opt = o.siano
	loadFW := func() (*siano.Firmware, error) {
		var errs []error
		for _, p := range firmwarePaths(o) {
			fw, err := siano.LoadFirmware(p)
			if err == nil {
				fmt.Fprintf(log, "firmware: %s\n", p)
				return fw, nil
			}
			errs = append(errs, err)
		}
		return nil, fmt.Errorf("ファーム %s が読めない（linux-firmware から取って置くか、--firmware で渡す）: %w",
			siano.FirmwareName, errors.Join(errs...))
	}
	if err := dev.Init(loadFW); err != nil {
		dev.Close()
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return &sianoTuner{dev: dev}, nil
}

func (t *sianoTuner) Path() string { return t.dev.USB.Path() }

func (t *sianoTuner) Tune(ch int, o *options, log io.Writer) error {
	return t.dev.Tune(o.frequency())
}

func (t *sianoTuner) StartTS(o *options, log io.Writer) {
	if o.siano.TSE {
		if err := t.dev.EnableTS(); err != nil {
			fmt.Fprintf(log, "siano: TSE_ENABLE: %v\n", err)
		}
	}
	// 選局の直後は機器が INTERFACE_LOCK/UNLOCK を出していて、その間の要求は返事が来ないことがあるので、復調を待ったあとに足す
	for _, pid := range o.pids {
		if err := t.dev.AddPID(pid); err != nil {
			fmt.Fprintln(log, err)
			continue
		}
		t.pids = append(t.pids, pid)
	}
	t.dev.FlushTS()
}

func (t *sianoTuner) Signal() (string, bool, error) {
	s, err := t.dev.Stats()
	if err != nil {
		return "", false, err
	}
	return fmt.Sprintf("SNR: %d dB, RSSI: %d dBm, rf %v, demod %v (%d Hz)",
		s.SNR, s.RSSI, s.RFLocked, s.DemodLocked, s.Frequency), s.DemodLocked, nil
}

func (t *sianoTuner) TS() <-chan []byte { return t.dev.TS() }

func (t *sianoTuner) Close() error {
	for _, pid := range t.pids {
		_ = t.dev.RemovePID(pid)
	}
	err := t.dev.Close()
	if t.dev.BadMessages > 0 || t.dev.DroppedTS > 0 {
		fmt.Fprintf(os.Stderr, "siano: %d bad messages, %d dropped TS chunks\n", t.dev.BadMessages, t.dev.DroppedTS)
	}
	return err
}

// uotTuner はヒロ・コーポレーション UOT-100。
// 返事と TS が同じエンドポイントに来るので、TS を受け始めたあとは状態を読まない（最後に読んだ値を返す）。
type uotTuner struct {
	dev       *uot100.Device
	last      byte
	streaming bool
}

func openUOT100(path string, o *options, log io.Writer) (tuner, error) {
	fmt.Fprintln(log, "UOT-100: 受信はまだ確かめていない（初期化と選局、PLL のロックまで実機で確認済み）")
	dev, err := uot100.Open(path, log)
	if err != nil {
		return nil, err
	}
	return &uotTuner{dev: dev}, nil
}

func (t *uotTuner) Path() string { return t.dev.USB.Path() }

func (t *uotTuner) Tune(ch int, o *options, log io.Writer) error {
	return t.dev.Tune(o.frequency())
}

func (t *uotTuner) StartTS(o *options, log io.Writer) {
	if err := t.dev.StartTS(); err != nil {
		fmt.Fprintf(log, "UOT-100: TS を受け始められない: %v\n", err)
		return
	}
	t.streaming = true
}

func (t *uotTuner) Signal() (string, bool, error) {
	if !t.streaming {
		v, err := t.dev.Status()
		if err != nil {
			return "", false, err
		}
		t.last = v
	}
	locked := t.last == uot100.LockValue
	return fmt.Sprintf("state: %#02x (locked %v)", t.last, locked), locked, nil
}

func (t *uotTuner) TS() <-chan []byte { return t.dev.TS() }

func (t *uotTuner) Close() error {
	err := t.dev.Close()
	if t.dev.StatusChunks > 0 {
		fmt.Fprintf(os.Stderr, "UOT-100: %d status chunks\n", t.dev.StatusChunks)
	}
	return err
}

// gvsc200Tuner は I-O DATA GV-SC200（SEGCLIP）。
type gvsc200Tuner struct {
	dev *gvsc200.Device
}

func openGVSC200(path string, _ *options, log io.Writer) (tuner, error) {
	dev, err := gvsc200.Open(path, log)
	if err != nil {
		return nil, err
	}
	return &gvsc200Tuner{dev: dev}, nil
}

func (t *gvsc200Tuner) Path() string { return t.dev.USB.Path() }

func (t *gvsc200Tuner) Tune(ch int, _ *options, _ io.Writer) error {
	return t.dev.Tune(ch)
}

func (t *gvsc200Tuner) StartTS(_ *options, log io.Writer) {
	if err := t.dev.StartTS(); err != nil {
		fmt.Fprintf(log, "GV-SC200: TS を受け始められない: %v\n", err)
	}
}

func (t *gvsc200Tuner) Signal() (string, bool, error) {
	st, err := t.dev.ReadDemod(gvsc200.RegLock)
	if err != nil {
		return "", false, err
	}
	lv, _ := t.dev.ReadDemod(gvsc200.RegLevel)
	locked := gvsc200.Locked(st)
	return fmt.Sprintf("state: %#02x, level: %#02x (locked %v)", st, lv, locked), locked, nil
}

func (t *gvsc200Tuner) TS() <-chan []byte { return t.dev.TS() }
func (t *gvsc200Tuner) Close() error      { return t.dev.Close() }

// gvsc400Tuner は I-O DATA GV-SC400（SEGCLIP）。
type gvsc400Tuner struct {
	dev *gvsc400.Device
}

func openGVSC400(path string, _ *options, log io.Writer) (tuner, error) {
	dev, err := gvsc400.Open(path, log)
	if err != nil {
		return nil, err
	}
	return &gvsc400Tuner{dev: dev}, nil
}

func (t *gvsc400Tuner) Path() string { return t.dev.USB.Path() }

func (t *gvsc400Tuner) Tune(ch int, _ *options, _ io.Writer) error {
	return t.dev.Tune(ch)
}

func (t *gvsc400Tuner) StartTS(_ *options, _ io.Writer) {
	t.dev.StartTS()
}

func (t *gvsc400Tuner) Signal() (string, bool, error) {
	s, err := t.dev.Signal()
	if err != nil {
		return "", false, err
	}
	locked := s.Locked()
	return fmt.Sprintf("state: %#02x, level: %#02x (locked %v)", s.LockState, s.Level, locked), locked, nil
}

func (t *gvsc400Tuner) TS() <-chan []byte { return t.dev.TS() }
func (t *gvsc400Tuner) Close() error      { return t.dev.Close() }

// waitLock は復調が固まるまで待つ（固まらなくても録り始める）。
func waitLock(t tuner, wait time.Duration, log io.Writer) {
	deadline := time.Now().Add(wait)
	for {
		text, locked, err := t.Signal()
		if err != nil {
			fmt.Fprintf(log, "signal: %v\n", err)
		} else {
			fmt.Fprintln(log, text)
		}
		if locked || time.Now().After(deadline) {
			return
		}
		time.Sleep(500 * time.Millisecond)
	}
}
