# KEIAN KDK-ONESEG-MINI/U2

## 1. 概要

| 項目 | 内容 |
|---|---|
| USB ID | `187f:0201`（Siano Nova B 共通 ID） |
| 放送波 | ワンセグ（UHF 13〜62ch） |
| B-CAS | 不要 |
| 中身 | Siano SMS1100（Nova B1）。付属ドライバーは BDA（`smsbda.sys`） |
| ファームウェア | 必要（`sms1xxx-hcw-55xxx-isdbt-02.fw`、70,472 バイト、`ISDBT 01.03.08.01`） |
| Linux | [reconeseg](../README.md)（`internal/siano`） |
| Windows | [BonDriver_ONESEG](https://github.com/waya0125/BonDriver_ONESEG) |

`187f:0201` は Siano Nova B の共通 ID のため、ほかの Nova B 搭載 ISDB-T 機器でも動作する可能性があります（未確認）。

## 2. 準備

1. udev ルールで `187f:0201` に書き込み権限を付与します（[README の「準備」](../README.md#準備)）。
2. `sms1xxx-hcw-55xxx-isdbt-02.fw` を用意します。  
   [linux-firmware](https://gitlab.com/kernel-firmware/linux-firmware) に再配布可（`LICENCE.siano`）として収録されています（2026-11-28 時点で main ブランチにあり、SHA-256 は `6baf6e87f3f845ea7678d664cb03e83579f6e95517ac1ad00eaaf6792e99f37b`）。ディストリビューションの `linux-firmware` パッケージで `/lib/firmware` に入っている場合は、圧縮されていれば展開して配置します。
3. ファームウェアは次のいずれかに置くか、`--firmware` で指定します。
   - 環境変数 `RECONESEG_FIRMWARE` のパス
   - `/usr/local/lib/reconeseg/sms1xxx-hcw-55xxx-isdbt-02.fw`
   - `/lib/firmware/sms1xxx-hcw-55xxx-isdbt-02.fw`
4. カーネルの `smsusb` が別版のファームウェアを先に読み込むのを防ぐため、`smsusb` を blacklist しておきます。

```text
# /etc/modprobe.d/reconeseg.conf
blacklist smsusb
```

## 3. 使い方

```bash
reconeseg --stats 19 30 test.ts
```

Siano 向けのオプションとして `--firmware FILE` と `--pid all|none|0x0,0x1fc8,...`（既定 `all` = `0x2000`）が使えます。

## 4. 動作確認の記録

2026-11-28 時点で 19ch にて確認しました。

| ファームウェア | 結果 |
|---|---|
| 付属 CD の `isdbt_nova_12mhz_b0.inp`（`ISDBT 02.00.44AES`） | 復調はロックするが TS 0 バイト（`TSE_ENABLE` を送っても同じ） |
| linux-firmware の `sms1xxx-hcw-55xxx-isdbt-02.fw`（`ISDBT 01.03.08.01`） | 30 秒で 1,660,604 バイト、約 389 kb/s。H.264 320x180 15fps・AAC 48kHz |

## 5. 注意事項

> [!IMPORTANT]
> **付属 CD のファームウェア（`isdbt_nova_12mhz_b0.inp`、`ISDBT 02.00.44AES`）は使えません。**  
> 選局と復調（SNR 18〜27 dB）までは通りますが、TS が 1 バイトも出力されません。

> [!NOTE]
> ファームウェアは機器の電源が入っている間は RAM に残ります。別のファームウェアへ切り替えるときは機器を抜き差ししてください（稼働中の入れ替えは機器が応答しなくなるため `reconeseg` では行いません）。

## 6. 技術メモ

手順と定数は Linux カーネルの `drivers/media/common/siano`・`drivers/media/usb/siano` を参照して独自に実装しました。

1. EP1 IN（Bulk）で受信を開始し、EP2 OUT（Bulk）へ 1 転送 1 メッセージで送信します。
2. `GET_VERSION_EX` で版を確認し、ROM のままならファームウェアを 240 バイトずつ `DATA_DOWNLOAD` で転送し、`DATA_VALIDITY`・`SWDOWNLOAD_TRIGGER` で起動します。
3. `INIT_DEVICE` で ISDB-T（BDA）モードへ切り替えます。
4. `ISDBT_TUNE`（チャンネル中心周波数、1 セグメント、水晶 12 MHz、セグメント 0）で選局します。
5. `GET_STATISTICS_EX` で復調ロックと SNR・RSSI を確認します。
6. `ADD_PID_FILTER` で通す PID を追加します（応答は返りません）。
7. `DVBT_BDA_DATA` で届く TS を 188 バイト境界へ揃えて出力します。
