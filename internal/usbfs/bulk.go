// SPDX-License-Identifier: MIT
// Copyright (c) 2026 waya0125

package usbfs

import (
	"errors"
	"fmt"
	"runtime"
	"syscall"
	"unsafe"
)

// usbdevfs_bulktransfer
type bulkTransfer struct {
	endpoint uint32
	length   uint32
	timeout  uint32
	data     uintptr
}

// usbdevfs_ioctl（インターフェースのドライバーへ ioctl を渡す入れ物）
type ifaceIoctl struct {
	ifno      int32
	ioctlCode int32
	data      uintptr
}

var (
	ioctlBulk  = ioc(iocRead|iocWrite, 2, unsafe.Sizeof(bulkTransfer{}))
	ioctlIoctl = ioc(iocRead|iocWrite, 18, unsafe.Sizeof(ifaceIoctl{}))
	// USBDEVFS_RESET は _IO('U', 20)
	ioctlReset = ioc(iocNone, 20, 0)
	// USBDEVFS_DISCONNECT は _IO('U', 22)、USBDEVFS_CONNECT は _IO('U', 23)
	ioctlDisconnect = ioc(iocNone, 22, 0)
	ioctlConnect    = ioc(iocNone, 23, 0)
)

// Bulk はバルク転送を 1 回だけ同期で行い、受け渡したバイト数を返す。
// endpoint の bit 7 が立っていれば IN（data に受け取る）。
// 受信の Stream が動いている間でも、OUT のエンドポイントへは使える。
func (d *Device) Bulk(endpoint uint8, data []byte, timeoutMS uint32) (int, error) {
	if len(data) == 0 {
		return 0, errors.New("バルク転送のデータが空")
	}
	xfer := bulkTransfer{
		endpoint: uint32(endpoint), length: uint32(len(data)), timeout: timeoutMS,
		data: uintptr(unsafe.Pointer(&data[0])),
	}
	n, err := ioctl(d.fd, ioctlBulk, uintptr(unsafe.Pointer(&xfer)))
	runtime.KeepAlive(data)
	if err != nil {
		return 0, fmt.Errorf("%s のエンドポイント %#02x へのバルク転送: %w", d.path, endpoint, err)
	}
	return int(n), nil
}

// DisconnectDriver はインターフェースにつながっているカーネルのドライバー（smsusb など）を外す。
// つながっていなければ ENODATA が返るが、それは失敗として扱わない。
func (d *Device) DisconnectDriver(number uint32) error {
	arg := ifaceIoctl{ifno: int32(number), ioctlCode: int32(ioctlDisconnect)}
	_, err := ioctl(d.fd, ioctlIoctl, uintptr(unsafe.Pointer(&arg)))
	if err == nil || errors.Is(err, syscall.ENODATA) {
		return nil
	}
	return fmt.Errorf("%s のインターフェース %d からカーネルのドライバーを外せない: %w", d.path, number, err)
}

// ConnectDriver は外していたカーネルのドライバー（usb-storage など）をインターフェースへ戻す。
func (d *Device) ConnectDriver(number uint32) error {
	arg := ifaceIoctl{ifno: int32(number), ioctlCode: int32(ioctlConnect)}
	_, err := ioctl(d.fd, ioctlIoctl, uintptr(unsafe.Pointer(&arg)))
	return err
}

// Reset は USBDEVFS_RESET を送る。
func (d *Device) Reset() error {
	_, err := ioctl(d.fd, ioctlReset, 0)
	return err
}
