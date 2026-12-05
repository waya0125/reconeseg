# I-O DATA GV-SC400（SEGCLIP）

## 1. 概要

| 項目 | 内容 |
|---|---|
| USB ID | `04bb:0525`（複合デバイス: Interface 0 がワンセグ、Interface 1 が内蔵 CD-ROM） |
| 放送波 | ワンセグ（UHF 13〜62ch） |
| B-CAS | 不要 |
| 通信方式 | USB Mass Storage（SCSI 独自コマンド `0xC0`）＋DES-ECB 暗号化 TS |
| ファームウェア | 不要 |
| Linux | [reconeseg](../README.md)（`internal/gvsc400` + `internal/iodata`） |
| Windows | [BonDriver_ONESEG](https://github.com/waya0125/BonDriver_ONESEG)（標準 USB Mass Storage 経由・Zadig 不要） |
| 公式ページ | [製品ページ](https://www.iodata.jp/product/av/tidegi/gv-sc400/)・[サポートライブラリ](https://www.iodata.jp/lib/product/g/3097.htm)（2026年12月時点） |

## 2. 準備

1. udev ルールで `04bb:0525` に書き込み権限を付与します（[README の「準備」](../README.md#準備)）。
2. `reconeseg` は起動時に Interface 0（`GV-SC400 Oneseg`）だけ `usb-storage` から切り離して `usbfs` で直接制御するため、カーネルドライバーの blacklist は不要です。

## 3. 使い方

```bash
reconeseg --stats 27 10 test.ts
```

## 4. 動作確認の記録

2026-12-05 時点で実機（`04bb:0525`）にてプロトコル検証および 27ch の受信・復号を確認しました（Go 版 `internal/gvsc400` は単体テスト `TestAuthenticateAndTune` で鍵交換・選局・状態取得を検証済み）。

| 検証項目 | 結果 |
|---|---|
| 鍵交換（`0x50` → `0x27` → `0x21` → `0x22` → `0x20`） | 実機 USB-ID `e75950d7`（LE）で認証通過 |
| UHF 27ch 選局・5 秒受信・DES-ECB 復号 | 1,328 パケット受信、`ffprobe` で H.264 320x180 14.99fps・HE-AAC 48kHz stereo・ARIB 字幕（Profile C）を認識 |

## 5. 注意事項

> [!IMPORTANT]
> **xHCI 環境の 64 バイト打ち切り問題への対処**  
> GV-SC400 の Interface 0 は USB 2.0 High-Speed（480 Mbps）で接続しながら、エンドポイント記述子に `wMaxPacketSize=64`（USB 2.0 仕様違反）を宣言しています。Linux の xHCI ドライバーは High-Speed Bulk を 512 バイト単位で扱うため、標準の `/dev/sg*`（`SG_IO`）経由で 3,008 バイト読むと 64 バイトでショートパケット終了してしまいます。  
> `reconeseg` では Interface 0 を `usbfs` で直接開き、512 バイトのバッファで 64 バイト単位に分割受信することでこの問題を回避しています。

## 6. 技術メモ

制御はすべて SCSI 独自コマンド `0xC0`（CBW 31 バイト / 16 バイト CDB）で行います。

1. `0x00`（8 バイト読出）でファームウェア文字列を取得します。切り離し直後に応答しない場合は `USBDEVFS_RESET` 後に再試行します。
2. `0x50`（4 バイト読出、リトルエンディアン）で固定 USB-ID を取得し、`internal/iodata` の 256 バイト鍵テーブル・`ROR32(id, 7)`・DES-ECB でセッション鍵を暗号化します。
3. 暗号化した 8 バイトを `0x27` の `CDB[4..11]`（Data-None）で送り、`0x21` → `0x22` → `0x20` で確定します。
4. `0x23`（`CDB[3]=ch`）→ `0x20` で選局し、`0x01`（`0x0a` でロック）・`0x02`（受信レベル）・`0x03`（品質 8 バイト）で状態を確認します。
5. `0x53`（3,008 バイト = 188 × 16）で暗号化 TS を読み出します。先頭 4 バイトのヘッダは 32bit バイトスワップされており（`raw[3] == 0x47`）、残り 184 バイトは 8 バイトごとに前後 4 バイトを入れ替えて DES-ECB 復号し、復号後の各 4 バイトもバイトスワップします（`iodata.DecryptTSPacket(..., true)`）。
6. 終了時は `0x42`（`CDB[3]=1`）でチューナーを停止します。
