# reconeseg

Linux 向けの、USB ワンセグチューナーの録画コマンドです。  
メーカーの違う機種を 1 つにまとめていて、違うのは制御の仕方だけです。出てくるのはどの機種もスクランブルの無いワンセグの TS です。  
cgo・libusb を使わず、Linux の usbfs に直接話す 1 つのバイナリです（作りは [recfriio](https://github.com/waya0125/recfriio)・[recdyna](https://github.com/waya0125/recdyna)・[recgvmvp](https://github.com/waya0125/recgvmvp) と同じ）。

## 対応機種

| 機器 | USB ID | 中身 | 状態 |
|---|---|---|---|
| KEIAN KDK-ONESEG-MINI/U2 | `187f:0201` | Siano SMS1100（Nova B1）。付属ドライバーは BDA（`smsbda.sys`） | 使える（2026-11-28、19ch で 30 秒・約 389 kb/s を確認） |
| ヒロ・コーポレーション UOT-100 | `10c4:2030` | SEAGRAND 製。Silicon Labs C8051F 系 + USBXpress（`SiUSBXp`）、受信部は HDMB-T100A/T100L・HJ1100T | 試験的（2026-11-28、初期化・選局・PLL のロックまでは実機で確認。復調がロックせず、TS はまだ受けられていない） |
| I-O DATA GV-SC200 | `04bb:051d` | 独自のバルク素通しドライバー（`GVSC200.sys`）。選局は SEG CLIP（`OneSegPc.exe`）が行う | 使えない（付属アプリが機器と暗号の鍵を交換しており、これは保護の仕組みなので reconeseg では実装しない） |

`187f:0201` は Siano Nova B の共通の ID なので、ほかの Nova B の ISDB-T 機器でも動くかもしれません（未確認）。

## 関連プロジェクト

- Windows（TVTest・EDCB）で使う BonDriver: [BonDriver_ONESEG](https://github.com/waya0125/BonDriver_ONESEG)

## 必要なもの

- KDK-ONESEG-MINI/U2: Siano の ISDB-T 用ファーム `sms1xxx-hcw-55xxx-isdbt-02.fw`（70,472 バイト、`ISDBT 01.03.08.01`）。  
  [linux-firmware](https://gitlab.com/kernel-firmware/linux-firmware) に再配布可（`LICENCE.siano`）として入っています
  （2026-11-28 時点で main ブランチにあり、sha256 は `6baf6e87f3f845ea7678d664cb03e83579f6e95517ac1ad00eaaf6792e99f37b`）。
  ディストリビューションの linux-firmware パッケージで `/lib/firmware` に入っていることもあります（圧縮されている場合は展開して置きます）。
  次のどれかに置くか、`--firmware` で渡します。
  - 環境変数 `RECONESEG_FIRMWARE` に書いた場所
  - `/usr/local/lib/reconeseg/sms1xxx-hcw-55xxx-isdbt-02.fw`
  - `/lib/firmware/sms1xxx-hcw-55xxx-isdbt-02.fw`

  **付属 CD のファーム（`isdbt_nova_12mhz_b0.inp`、`ISDBT 02.00.44AES`）は使えません。**
  選局と復調（SNR 18〜27 dB）まではできますが、TS を 1 つも出しませんでした。
  古い記事（[OneSeg24forLinux の Siano 導入記事](https://www.eonet.ne.jp/~y-katow/OneSeg24forLinux-Siano-UbuntuServer12.04LTS.html)）にも同じことが書かれています。

  ファームは機器の電源が入っている間は残ります。別のファームに替えるときは、機器を抜き差ししてください
  （動いているファームの入れ替えは、試すと機器が応答しなくなったので reconeseg ではやりません）。

  なお `/lib/firmware/isdbt_nova_12mhz_b0.inp` があると、カーネルの `smsusb` が機器を取って CD 版などのファームを入れてしまいます。
  reconeseg は開くときに `smsusb` を外しますが、ファームが入ったあとでは替えられないので、`smsusb` を blacklist しておくのが確実です。

  ```text
  # /etc/modprobe.d/reconeseg.conf
  blacklist smsusb
  ```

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
| `--firmware FILE` | （Siano）ファームのファイル（ROM のままのときだけ使う） |
| `--pid all\|none\|0x0,0x1fc8,...` | （Siano）チップの PID フィルターに足す PID。既定の `all` は全部を通す `0x2000` |
| `--trace` | 機器とのやり取り（TS 以外）を書く（調べる用） |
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
5. `GET_STATISTICS_EX` で復調のロックと SNR・RSSI を見る（ROM の版が古くても、ISDB-T のファームはこちらに正しく答える）
6. `ADD_PID_FILTER` で通す PID を足す（返事は来ない。Windows のドライバーも待っていない）
7. `DVBT_BDA_DATA` で届く中身が TS（188 バイトの区切りにそろえて書き出す）

## UOT-100 の動かし方（試験的）と GV-SC200

UOT-100 はファームが要りません。手順は Windows の付属アプリとドライバーの動きから起こしたもので、**受信（復調のロックと TS）はまだ確かめていません**。

- UOT-100: 開くときに USBXpress を有効にするベンダー要求（`bmRequestType=0x40, bRequest=0x02, wValue=2`）を送り、
  EP2 OUT に 5 バイトの命令（`00 装置 reg 値 00` で書く、`01 装置 reg ff ff` で読む）を送ります。
  装置 1（チューナー）に 70 組、調整、装置 0（復調）に 24 組を書いて初期化し、選局は分数 N の PLL（基準 16 MHz）と VCO の表で行います。
  ロックは装置 0 の reg 0x32 が `0x0a`。TS は `02 00 00 00 00` を送ったあと EP2 IN から 197 バイトずつ受けます（形はまだ未確認）。
  返事と TS が同じエンドポイントなので、TS を受け始めたあとは状態を読みません。
  付属アプリ（`uot_100.exe`）の USB の操作はこれで全部で、鍵の交換などの保護は見当たりません。
- GV-SC200: 付属アプリ（`OneSegPc.exe`）は、初期化の前に機器と暗号の鍵を交換しています
  （`USBIDReq`：命令 `0x50` で 4 バイトを受ける → `ExEncKey`：鍵を作る → `SendKey`：命令 `0x51` で 8 バイトを送る）。
  これは機器の保護の仕組みなので reconeseg では実装せず、GV-SC200 は使えないままにしています。
  鍵の交換を除いた制御（`internal/gvsc200`）は調べた記録として残しています。

2026-11-28 の試験では、UOT-100 は屋内アンテナ・窓際のどちらでも reg 0x32 が `02` のままでした（同じ時間に KDK-ONESEG-MINI/U2 は受信できていた）。
アプリと同じ手順なので、残る原因は電波か機器そのものと考えています。付属アプリで受信できるかを確かめるのが次の切り分けです。

## 確認した結果（2026-11-28、KDK-ONESEG-MINI/U2、19ch）

| ファーム | 結果 |
|---|---|
| 付属 CD の `isdbt_nova_12mhz_b0.inp`（`ISDBT 02.00.44AES`） | 復調はロックするが TS 0 バイト（`TSE_ENABLE` を送っても同じ） |
| linux-firmware の `sms1xxx-hcw-55xxx-isdbt-02.fw`（`ISDBT 01.03.08.01`） | 30 秒で 1,660,604 バイト、約 389 kb/s。H.264 320x180 15fps・AAC 48kHz |

手順と値は Linux の `drivers/media/common/siano`・`drivers/media/usb/siano` を読んで調べました（コードは書き下ろし）。
