# karikari-kun

ストレージのアクセスに合わせて、HDD の「カリカリ」という音を鳴らすジョークアプリです。物理ディスク全体の読み書き回数を監視し、アクセスが多いほど頻繁に合成音を鳴らします。アイドル時は無音です。

## 使い方

Windows 10/11 の AMD64 または ARM64 向けの ZIP を [Releases](https://github.com/7474/karikari-kun/releases) からダウンロードし、展開します。ターミナルで次を実行してください。

```powershell
.\karikari-kun.exe
```

停止するには `Ctrl+C` を押します。主なオプションは次の通りです。

- `-volume 0.5`: 音量を `0`〜`1` で指定します（既定値 `0.5`、`0` は無音）。
- `-threshold 1.0`: 音を鳴らし始める最小の `Disk Transfers/sec`（既定値 `1.0`）。背景 I/O で鳴りすぎる場合に上げてください。
- `-verbose`: サンプリングした `Disk Transfers/sec` を標準出力に表示します。
- `-version`: バージョンを表示して終了します。

Windows の既定の再生デバイスと、利用可能な `PhysicalDisk` パフォーマンスカウンターが必要です。起動時にこれらを利用できない場合はエラーを表示して終了します。実行中にスリープ復帰やオーディオデバイス切替などで一時的なエラーが発生した場合は、警告を表示して自動的に再接続を試みます。

これは実際の HDD 録音ではなく合成音です。アクセス音の頻度には上限があり、SSD を含む全物理ディスクの I/O を対象にします。

## ビルド・テスト

Go 1.27 以降が必要です。

```powershell
go test ./...
$env:GOOS = "windows"
$env:GOARCH = "amd64" # ARM64 の場合は "arm64"
go build -o karikari-kun.exe .
```

`v` で始まるタグを push すると、CI 成功後に両アーキテクチャの ZIP を GitHub Release に公開します。既存の Release がある場合はその内容を維持し、同名の ZIP は置き換えます。
