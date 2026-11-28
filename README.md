# reconeseg

Linux 向けの、USB ワンセグチューナーの録画コマンドです。  
メーカーの違う機種を 1 つにまとめていて、違うのは制御の仕方だけです。出てくるのはどの機種もスクランブルの無いワンセグの TS です。  
cgo・libusb を使わず、Linux の usbfs に直接話す 1 つのバイナリです（作りは [recfriio](https://github.com/waya0125/recfriio)・[recdyna](https://github.com/waya0125/recdyna)・[recgvmvp](https://github.com/waya0125/recgvmvp) と同じ）。

## 対応機種

| 機器 | USB ID | 中身 | 状態 |
|---|---|---|---|
| KEIAN KDK-ONESEG-MINI/U2 | `187f:0201` | Siano SMS1xxx（Nova B）。付属ドライバーは BDA（`smsbda.sys`） | 実装済み・実機確認中 |
| ヒロ・コーポレーション UOT-100 | `10c4:2030` | SEAGRAND 製。Silicon Labs C8051F 系 + USBXpress（`SiUSBXp`）、受信部は HDMB-T100A/T100L・HJ1100T | 制御の手順を調査中 |
| I-O DATA GV-SC200 | `04bb:051d` | 独自のバルク素通しドライバー（`GVSC200.sys`）。選局は SEG CLIP（`OneSegPc.exe`）が行う | 制御の手順を調査中 |

`187f:0201` は Siano Nova B の共通の ID なので、ほかの Nova B の ISDB-T 機器でも動くかもしれません（未確認）。

## 関連プロジェクト

- Windows（TVTest・EDCB）で使う BonDriver: [BonDriver_ONESEG](https://github.com/waya0125/BonDriver_ONESEG)

## 必要なもの

- KDK-ONESEG-MINI/U2: 付属 CD にある ISDB-T 用のファーム `isdbt_nova_12mhz_b0.inp`（104,124 バイト）。  
  メーカーの著作物なので、このリポジトリには含めていません。  
  次のどれかに置くか、`--firmware` で渡します。
  - 環境変数 `RECONESEG_FIRMWARE` に書いた場所
  - `/usr/local/lib/reconeseg/isdbt_nova_12mhz_b0.inp`
  - `/lib/firmware/isdbt_nova_12mhz_b0.inp`

  なお `/lib/firmware` に置くと、カーネルの `smsusb` が機器を取るようになります。
  reconeseg は開くときに `smsusb` を外してから使いますが、DVB の機器として使わないなら
  `/usr/local/lib/reconeseg` に置くか、`smsusb` を blacklist する方が素直です。

## ビルド

Go 1.24 以上が必要です。

```bash
CGO_ENABLED=0 go build -o bin/ ./cmd/...
```

手元に Go を入れない場合は、Docker の Go で作れます。

```bash
scripts/go.sh build -o bin/ ./cmd/...
```

## 準備

udev で、使う機器の USB ID に書き込み権限を与えます。

```text
# /etc/udev/rules.d/60-reconeseg.rules
SUBSYSTEM=="usb", ATTR{idVendor}=="187f", ATTR{idProduct}=="0201", MODE="0666"
SUBSYSTEM=="usb", ATTR{idVendor}=="10c4", ATTR{idProduct}=="2030", MODE="0666"
SUBSYSTEM=="usb", ATTR{idVendor}=="04bb", ATTR{idProduct}=="051d", MODE="0666"
```

## 使い方

```text
reconeseg [オプション] チャンネル 秒 出力先
```

| 引数 | 中身 |
|---|---|
| チャンネル | `13`〜`62`（地デジの UHF のチャンネル。その局のワンセグを受ける） |
| 秒 | 録る長さ。`-` なら止められるまで（SIGINT・SIGTERM で止まる） |
| 出力先 | 書き出すファイル。`-` なら標準出力 |

| オプション | 中身 |
|---|---|
| `--device /dev/bus/usb/BBB/DDD` | 使う機器を直接選ぶ |
| `--index N` | 対応機種を見つけた順（0 から）で選ぶ。既定の `-1` は空いているもの |
| `--firmware FILE` | （Siano）ファームのファイル |
| `--pid all\|none\|0x0,0x1fc8,...` | （Siano）チップの PID フィルターに足す PID。既定の `all` は全部を通す `0x2000` |
| `--lock-wait 秒` | 選局のあと、復調が固まるのを待つ長さ（既定 5 秒） |
| `--stats` | 終わりに TS のヘッダーを数えた結果を書く |

例:

```bash
reconeseg --stats 27 30 test.ts
```

## Siano の動かし方（KDK-ONESEG-MINI/U2）

1. EP1 IN（バルク）で受け始め、EP2 OUT（バルク）へメッセージを送る（1 転送 1 メッセージ）
2. `GET_VERSION_EX` で版を読み、ROM のままならファームを 240 バイトずつ `DATA_DOWNLOAD` で送り、`DATA_VALIDITY`・`SWDOWNLOAD_TRIGGER` で動かす
3. `INIT_DEVICE` で ISDB-T（BDA）のモードにする
4. `ISDBT_TUNE`（チャンネルの中心周波数、1 セグメント、水晶 12 MHz、セグメント 0）で選ぶ
5. `ADD_PID_FILTER` で通す PID を足す
6. `DVBT_BDA_DATA` で届く中身が TS

手順と値は Linux の `drivers/media/common/siano`・`drivers/media/usb/siano` を読んで調べました（コードは書き下ろし）。
