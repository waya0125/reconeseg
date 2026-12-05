# reconeseg

Linux 向けの USB ワンセグチューナー録画コマンドです。  
メーカーの異なる機種を 1 つにまとめており、違いは各デバイスの制御部分だけで、出力されるのはいずれもスクランブルの無いワンセグ TS です。  
cgo・libusb を使わず、Linux の `usbfs` と直接通信する単一バイナリとして動作します（作りは [recfriio](https://github.com/waya0125/recfriio)・[recdyna](https://github.com/waya0125/recdyna)・[recgvmvp](https://github.com/waya0125/recgvmvp) と同じ）。

## 対応機種

| 機種 | USB ID | 方式 | 状態 | 詳細・動作確認 |
|---|---|---|---|---|
| KEIAN KDK-ONESEG-MINI/U2 | `187f:0201` | Siano SMS1100（Nova B1） | 動作確認済み（19ch） | [docs/KDK-ONESEG-MINI-U2.md](docs/KDK-ONESEG-MINI-U2.md) |
| I-O DATA GV-SC400（SEGCLIP） | `04bb:0525` | SCSI BOT `0xC0`＋DES-ECB | 対応済み（実機プロトコル確認済み・27ch） | [docs/GV-SC400.md](docs/GV-SC400.md) |
| I-O DATA GV-SC200（SEGCLIP） | `04bb:051d` | Bulk I2C＋DES-ECB | 動作確認済み（19ch） | [docs/GV-SC200.md](docs/GV-SC200.md) |
| ヒロ・コーポレーション UOT-100 | `10c4:2030` | USBXpress（SEAGRAND） | 試験的（初期化・選局まで、TS 未確認） | [docs/UOT-100.md](docs/UOT-100.md) |

## 関連プロジェクト

- Windows（TVTest・EDCB）向け BonDriver: [BonDriver_ONESEG](https://github.com/waya0125/BonDriver_ONESEG)
- 手元のチューナーの動作確認の一覧: [チューナー動作確認一覧](https://waya0125.github.io/tuners/)

## 必要なもの

- **KDK-ONESEG-MINI/U2 のみ**: Siano ISDB-T 用ファームウェア `sms1xxx-hcw-55xxx-isdbt-02.fw`（入手先と配置手順は [docs/KDK-ONESEG-MINI-U2.md](docs/KDK-ONESEG-MINI-U2.md#2-準備) を参照）。
- **GV-SC400・GV-SC200・UOT-100**: 外部ファームウェアは不要です。

ファームウェアはメーカーの著作物のため、このリポジトリには含めていません。

## ビルド

Go 1.24 以上が必要です。

```bash
CGO_ENABLED=0 go build -o bin/ ./cmd/...
```

ホストに Go を入れない場合は、Docker の Go でビルド・テストできます。

```bash
scripts/go.sh test ./...
scripts/go.sh build -o bin/ ./cmd/...
```

## 準備

udev ルールで、使う機器の USB ID に書き込み権限を与えます。

```text
# /etc/udev/rules.d/60-reconeseg.rules
SUBSYSTEM=="usb", ATTR{idVendor}=="187f", ATTR{idProduct}=="0201", MODE="0666"
SUBSYSTEM=="usb", ATTR{idVendor}=="04bb", ATTR{idProduct}=="0525", MODE="0666"
SUBSYSTEM=="usb", ATTR{idVendor}=="04bb", ATTR{idProduct}=="051d", MODE="0666"
SUBSYSTEM=="usb", ATTR{idVendor}=="10c4", ATTR{idProduct}=="2030", MODE="0666"
```

機種固有の準備（Siano の `smsusb` blacklist など）は各機種のドキュメントを参照してください。

- KDK-ONESEG-MINI/U2: [docs/KDK-ONESEG-MINI-U2.md](docs/KDK-ONESEG-MINI-U2.md#2-準備)
- GV-SC400: [docs/GV-SC400.md](docs/GV-SC400.md#2-準備)
- GV-SC200: [docs/GV-SC200.md](docs/GV-SC200.md#2-準備)
- UOT-100: [docs/UOT-100.md](docs/UOT-100.md#2-準備)

## 使い方

```text
reconeseg [オプション] チャンネル 秒 出力先
```

| 引数 | 内容 |
|---|---|
| チャンネル | `13`〜`62`（地デジ UHF の物理チャンネル） |
| 秒 | 録画する秒数。`-` なら SIGINT・SIGTERM で止めるまで継続 |
| 出力先 | 書き出すファイルパス。`-` なら標準出力 |

| オプション | 内容 |
|---|---|
| `--device /dev/bus/usb/BBB/DDD` | 使う機器をパスで直接指定 |
| `--index N` | 対応機種を見つけた順（0 始まり）で選択。既定の `-1` は空いている最初の台 |
| `--firmware FILE` | （Siano）ファームウェアファイルのパス |
| `--pid all\|none\|0x0,0x1fc8,...` | （Siano）PID フィルターへ追加する PID。既定の `all` は `0x2000` |
| `--trace` | 機器との制御メッセージ（TS 以外）をログ出力 |
| `--lock-wait 秒` | 選局後の復調ロック待ち上限（既定 5 秒） |
| `--stats` | 終了時に TS ヘッダ集計（パケット数・sync_err・tei・cc_err・上位 PID）を表示 |

実行例:

```bash
# 19ch を 30 秒録画して TS 統計を表示
reconeseg --stats 19 30 test.ts

# 標準出力へ流し続ける（Mirakurun 等から呼び出す構成）
reconeseg 19 - - | ffplay -
```

## 構成

メーカー共通の処理と機種固有の制御をパッケージ単位で分離しています。

- `internal/iodata`: I-O DATA SEGCLIP 共通ライブラリ（DES-ECB 鍵導出・188B TS 復号）
- `internal/gvsc400`: I-O DATA GV-SC400（`04bb:0525`、SCSI BOT `0xC0`）
- `internal/gvsc200`: I-O DATA GV-SC200（`04bb:051d`、Bulk I2C）
- `internal/siano`: KEIAN KDK-ONESEG-MINI/U2（`187f:0201`、Siano SMS1100）
- `internal/uot100`: ヒロ・コーポレーション UOT-100（`10c4:2030`、USBXpress）
- `internal/usbfs`: cgo・libusb 不要の Linux `usbfs` ioctl ラッパー
- `internal/cli` / `internal/tscheck`: CLI・TS 同期アライナー・統計集計

## 注意事項

- 機種ごとの制約（Siano の付属 CD 版ファーム不可、GV-SC400 の xHCI 64 バイト打ち切り回避、GV-SC200 の `0x51` 初回ラッチ仕様など）は `docs/` 配下の各機種ドキュメントにまとめています。

## ライセンス

MIT License（[LICENSE](LICENSE)）
