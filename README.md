# Wi-Fi-Tuner

TP-Link Archer AX23V（JP/1.0）向けの家庭内ネットワーク診断ツールです。andline光のv6プラス（MAP-E）環境で、有線PCからの回線診断と、Pixel 6aやFire HD 10（第13世代）のWi-Fi測定を行えます。

[Windows 10（64ビット）版のダウンロード](https://github.com/djnagodjango1000-glitch/Wi-Fi-Tuner/releases)

## 使い方

1. ZIPを展開し、有線で接続したWindows 10のPCで `Wi-Fi-Tuner.exe` を起動します。
2. PCの画面で「接続診断」を実行し、既定ゲートウェイへの応答と、IPv4・IPv6それぞれのHTTPS到達性を確認します。
3. 「端末測定」のQRコードをPixel 6aやFire HD 10で読み、普段使う場所で「変更前」の測定を行います。QRコードを読み取れない場合は、PCに表示されたアドレスと接続コードを入力します。
4. 「設定ガイド」を確認し、TP-Linkの管理画面で設定をバックアップしてからチャネルや帯域幅を一つ変更します。
5. 同じ端末・場所で「変更後」を測り、「測定履歴」で下り・上り・応答時間を比較します。履歴はCSVで保存できます。

端末測定は端末と有線PCの間のLAN内通信です。PCの診断結果はそれぞれの通信方式で外部に到達できたかを示します。MAP-Eの接続状態はルーターの管理画面で確認してください。

起動時にブラウザが開かない場合や、端末から接続できない場合は、同梱の日本語ガイドを参照してください。 [README-ja.txt](README-ja.txt)

## ソースからビルド

Go 1.24以降が必要です。Windows 10（x64）のPowerShellで、リポジトリのルートから実行します。

```powershell
go build -trimpath -o Wi-Fi-Tuner.exe .
```

## 動作確認の範囲

Windows x64向けにビルド済みです。Linux上のブラウザで、端末の接続、LAN内の測定、履歴保存、前後比較、CSV出力を確認しました。Windows 10とAX23Vの実機での確認は残っています。

## 参考資料

- [TP-Link Archer AX23V（JP）V1 ユーザーガイド](https://www.tp-link.com/jp/document/92516/)
