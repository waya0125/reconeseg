# I-O DATA GV-SC200（SEGCLIP）

## 1. 概要

| 項目 | 内容 |
|---|---|
| USB ID | `04bb:051d`（USB 1.1 Full Speed 12 Mbps） |
| 放送波 | ワンセグ（UHF 13〜62ch） |
| B-CAS | 不要 |
| 通信方式 | Vendor Specific（Bulk `EP 0x01` OUT / `0x82` IN / `0x84` IN）＋I2C 制御＋DES-ECB 暗号化 TS |
| ファームウェア | 不要 |
| Linux | [reconeseg](../README.md)（`internal/gvsc200` + `internal/iodata`） |
| Windows | [BonDriver_ONESEG](https://github.com/waya0125/BonDriver_ONESEG)（WinUSB 経由・Zadig 必要） |
| 公式ページ | [製品ページ](https://www.iodata.jp/product/av/analog/gv-sc200/)・[サポートライブラリ](https://www.iodata.jp/lib/product/g/2436.htm)（2026年12月時点） |

## 2. 準備

1. udev ルールで `04bb:051d` に書き込み権限を付与します（[README の「準備」](../README.md#準備)）。
2. ファームウェアの配置やカーネルドライバーの blacklist は不要です。

## 3. 使い方

```bash
reconeseg --stats 19 10 test.ts
```

## 4. 動作確認の記録

2026-12-05 時点で実機（`04bb:051d`、`id=b2bf4c5d`）にて Go 版 `reconeseg` で 19ch の受信・復号を確認しました。

| 検証項目 | 結果 |
|---|---|
| `reconeseg --stats 19 3` | `state: 0x0a, level: 0xc1 (locked true)`、3.00 秒で 147,016 バイト（782 パケット、`sync_err=0`） |
| `ffprobe` 解析 | `Program 1408`、Video: H.264 320x180 14.99fps・Audio: HE-AAC 48kHz stereo 57 kb/s を認識 |

## 5. 注意事項

> [!IMPORTANT]
> **セッション鍵（`0x51`）は USB 通電後の初回のみ保持されます。**  
> GV-SC200 は USB 通電後に最初に受信した `0x51` のセッション鍵を保持し続け、以後の `0x51` や `USBDEVFS_RESET` では上書きされません。`reconeseg` は固定セッション鍵を使うため、通電後に `reconeseg` で開始すれば抜き差しなしで繰り返し録画できますが、別の鍵を送った別ツールを実行した直後は USB の抜き差しが必要です。

## 6. 技術メモ

1. **認証（`0x50` → `0x51`）**: `EP 0x01` へ `[0x50]` を送り、`EP 0x82` から 4 バイトのビッグエンディアン USB-ID を受けます。GV-SC400 と同一の `internal/iodata`（256 バイト鍵テーブル・`ROR32(id, 7)`・DES-ECB）で暗号化した 8 バイトを `[0x51] + resp8`（9 バイト）として `EP 0x01` へ送ります。
2. **I2C 制御**:
   - 復調 IC（`0x77`）1 バイト書込: `[0x12, 0x77, 0x02, reg, val]`
   - 復調 IC 連続書込: `[0x12, 0x77, len, data...]`（初期化時は 26 組 = 52 バイト）
   - 復調 IC 1 バイト読出: `[0x10, 0x77, 0x01, reg]` → `EP 0x82` から 1 バイト
   - チューナー IC（`0x60`）書込: `[0x13, 0x77, 0x60, 0x04, 0x02, 0x01, reg, val]`
3. **選局・状態確認**: UHF 13〜62ch の分周値は `0x33d0 + (ch - 13) * 0xa8` で、チューナー `0x60` の `reg 0x06`（上位）・`0x07`（下位）へ書き込み、10ms 待機後に復調 `0x77` の `reg 0x01 = 0x02` を書きます。ロック状態は `reg 0x32`（`0x0a` でロック）、受信レベルは `reg 0x36` です。
4. **TS 受信・復号**: `EP 0x84` から 188 バイト単位で受信します。GV-SC400 と異なり 32bit バイトスワップは不要で（`raw[0] == 0x47`）、ペイロード 184 バイトを 8 バイトごとに前後 4 バイト入れ替えて DES-ECB 復号し、そのまま出力します（`iodata.DecryptTSPacket(..., false)`）。
5. **終了時**: 復調 `0x77` の `reg 0x01 = 0x01` を書いて停止します。
