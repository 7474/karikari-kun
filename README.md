# karikari-kun

ストレージのアクセスに合わせて、HDD の「カリカリ」という音を鳴らすジョークアプリです。物理ディスク全体の読み書き回数を監視し、アクセスが多いほど頻繁に合成音を鳴らします。アイドル時は無音です。

## 使い方

Windows 10/11 の AMD64 または ARM64 向けの ZIP を [Releases](../../releases) からダウンロードし、展開します。ターミナルで次を実行してください。

```powershell
.\karikari-kun.exe
```

停止するには `Ctrl+C` を押します。音量は `-volume 0.2` のように 0〜1 で指定できます（既定値 0.5、0 は無音）。Windows の既定の再生デバイスと、利用可能な `PhysicalDisk` パフォーマンスカウンターが必要です。カウンターを読み取れない場合や音声を再生できない場合はエラーを表示して終了します。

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