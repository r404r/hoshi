<div align="center">

<h1>hoshi</h1>

<strong>クロスプラットフォーム ターミナル AI チャットツール</strong>

Linux · macOS · Windows

[![Release](https://img.shields.io/github/v/release/iamcheyan/hoshi)](https://github.com/iamcheyan/hoshi/releases)
[![Go](https://img.shields.io/badge/Go-1.26-00ADD8?logo=go&logoColor=white)](go.mod)
[![License](https://img.shields.io/badge/License-MIT-blue)](LICENSE)

[インストール](#インストール) · [クイックスタート](#クイックスタート) · [機能](#機能) · [コマンド](#コマンド) · [ドキュメント](#ドキュメント)

</div>

起動すると即座に入力欄に入り、Markdown をストリーミングレンダリングし、ステータスバーに使用量とコストをリアルタイム表示。
AWS Bedrock · OpenAI 互換 API（ローカル Ollama 含む）· Anthropic ネイティブプロトコル · Intel NPU ローカル推論に対応。

## インストール

```bash
# GitHub Releases からダウンロード（プラットフォームに応じて変更）
asset=hoshi-linux-amd64
awk -v f="$asset" '$2 == f { print }' SHA256SUMS | sha256sum --check - &&
  install -D -m 755 "$asset" "$HOME/.local/bin/hoshi"
hoshi --version
```

```bash
# ソースからビルド
git clone -b main https://github.com/iamcheyan/hoshi.git
cd hoshi && go test ./... && go build -o ./dist/hoshi ./cmd/hoshi
```

## クイックスタート

```bash
# AWS Bedrock（デフォルトバックエンド）
aws sso login --profile work-sso
hoshi --profile work-sso --region us-east-1 --model amazon.nova-lite-v1:0

# OpenAI 互換 / Ollama
hoshi --provider openai --model qwen2.5:1.5b

# 単発質問
hoshi -p "このログを説明して" < input.log

# ファイル添付
hoshi --name "読書ノート" @notes.md "第3章を要約して"
```

初回起動時にモデルが未設定の場合、対話式選択メニューが表示されます。
チャット内で `/model` と入力すればいつでも切り替え可能。

### 起動診断ログの収集

`hoshi --debug-startup --provider openai --model qwen2.5:1.5b` のように、`--debug-startup` をほかのオプションより前に指定してください。問題を再現して終了するか、起動エラーを待ちます。端末の表示が復元されると、`Hoshi startup logs:` に続いて保存先が表示されます。端末を閉じた場合は、Hoshi の状態ディレクトリにある `diagnostics/run-*` を作成時刻で探せます。状態ディレクトリは通常 `~/.local/state/hoshi`（Windows ではユーザーディレクトリ内の `.local\state\hoshi`）です。絶対パスの `XDG_STATE_HOME` を指定した場合はその配下の `hoshi`、既存の環境では旧名の `hanashi` が使われることもあります。

報告には該当するディレクトリの `.log` ファイルを添付してください。フロントエンド、新しく起動した共有ホスト、タブの子プロセスがそれぞれ、起動時間、接続待ち、ロック、エラー分類、終了を記録します。起動済みの共有ホストに接続した場合、今回のディレクトリに記録されるのはフロントエンドで、共有ホストは起動時の設定を使い続けます。ログには現在のユーザーだけがアクセスでき、プロンプト、会話内容、環境変数の値、認証情報、エラーの原文、個人のパスは記録されません。ログの作成や書き込みに失敗しても起動は続行されます。

## 機能

| | |
|---|---|
| **ワークスペースタブ** | 対話フルスクリーン端末で履歴が有効・モデル設定済み・個別セッションや位置引数未指定のときマルチタブホストを起動。`--no-tabs` で単一セッション UI に戻せます。タブを閉じても非表示になるだけでプロセスはバックグラウンドで継続します |
| **ツールモード** | `chat`（チャットのみ）· `readonly`（デフォルト: ls / find / grep / read）· `full`（+ write / edit / shell） |
| **コスト追跡** | トークン単位課金、キャッシュヒット率、コンテキスト占有率、累計金額 |
| **ストリーミング Markdown** | 生成しながら整形、履歴は元のフォーマットを保持 |
| **閲覧モード** | NORMAL で Vim スタイルの会話閲覧（`h/j/k/l`、`g/G`） |
| **タスクキュー** | 生成中も入力を継続でき、キュー内のメッセージはツール境界で自動挿入（割り込み / 後続のタイミング） |
| **プラグインシステム** | JSON manifest、`xerj` を提供 |
| **セッション永続化** | Pi v3 JSONL、ブランチ・fork・`/history` 検索と復元 |
| **Web チャット** | `Space w` または `/web start` でローカルのバックグラウンドサービスを起動。`/web status` でアドレスを確認し、`/web stop` で停止。全ワークスペースの会話を一覧に表示し、開くと所属ディレクトリを確認できます。ツールは使用しません。 |
| **プロバイダー自動検出** | 環境変数の API Key を自動認識、モデルリストを並行取得 |
| **Web 検索** | Tavily · Brave · SearXNG |
| **自動アップデート** | `hoshi update` または `/update`、SHA-256 検証 |

### キー操作

| キー | 動作 |
|------|------|
| `Esc` | INSERT から NORMAL に戻る、またはポップアップを閉じる；生成を中断しない |
| `Ctrl+C` | 生成を中断；空の入力欄で2回押すと終了 |
| `Enter` | 送信；生成中はキューに追加 |
| `/` · `@ファイル` | コマンド補全 · ローカルファイル添付（テキスト / PNG / JPEG、≤ 16 MiB） |
| `Alt+N` · `Alt+F` | タブ：新規タブを作成 · 現在のタブを分岐 |
| `Alt+T` · `Alt+Left/Right` | タブ：タブ一覧を開閉（非表示タブも含み Enter/クリックで再開）· 開いているタブを切替 |
| `Alt+W` · `Alt+D` | タブ：現在のタブを非表示（バックグラウンド実行は継続）· 分岐ベースとの差分を表示 |
| `Alt+S` · `Alt+R` · `Alt+Q` | タブ：現在のタブのプロセスを停止 · 再試行/再起動 · タブホストを終了 |
| 上部バーのマウス操作 | 左メニューで一覧開閉、タブクリックで切替、アクティブ/ホバー中の閉じるアイコンで非表示、右端 `+` で新規タブ |

## コマンド

| コマンド | 説明 |
|----------|------|
| `/model` | モデルの選択・ダウンロード（Ollama 自動検出対応） |
| `/think on\|off\|auto` | 推論モード（デフォルト off） |
| `/style brief\|normal\|detailed` | 回答スタイル（`chat-only` は `--style` 経由のみ） |
| `/harness chat\|readonly\|full` | ツール権限 |
| `/queue` | キューメッセージの管理（`steer` / `later` / `drop` / `clear`） |
| `/session` · `/history` | セッション情報 · 会話の検索と復元 |
| `/new` · `/fork` · `/tree` | 新規セッション · ブランチ · ブランチ切替 |
| `/tabnew` · `/tabfork [タスク]` · `/tabs` · `/tabclose` · `/tabdiff` | タブモード：新規タブ · 分岐（任意タスク指定可）· タブ一覧 · 非表示 · タブ差分表示 |
| `/compact [force]` | 会話履歴を要約。全履歴が保持される場合は [force](docs/configuration.md#context-compaction) で保持範囲を縮小 |
| `/tokens` · `/changes` | トークン使用量 · 今ターンファイル変更 |
| `/index` | ワークスペース検索（XERJ） |
| `/export` · `/update` · `/lang` | エクスポート · アップデート · 言語 |
| `:theme` · `Space u t` | 組み込みテーマ、カスタム JSON テーマ、インストール済みの Neovim テーマを選択 |

## カラーテーマ

NORMAL モードで `Space u t` を押し、テーマ名を入力して候補を絞り込み、`Enter` で適用します。履歴が有効な場合、Hoshi は選択したテーマを記憶します。今回の起動だけテーマを変更するには `hoshi --theme kanagawa` を使います。

### インストール済みの Neovim テーマを使う

`hoshi theme list --source nvim` で検出された配色を確認します。たとえば `nvim:retro-82` があれば、NORMAL モードで `:theme nvim:retro-82` と入力します。Hoshi はテーマを個別に管理するため、既定では Neovim 側で配色を変えても Hoshi の配色は変わりません。

**信頼できるプラグインだけを選んでください。** 初回の取り込み時やプラグインの更新後は、Hoshi がヘッドレスの Neovim で `init.lua` を読み込まずに配色スクリプトを実行し、結果をキャッシュします。個人設定も反映するには、[Neovim からスナップショットをエクスポート](docs/theme.md#import-a-neovim-colorscheme)してください。

### JSON テーマを作る

以下を `~/.config/hoshi/themes/ocean.json` に保存し、`:theme ocean` と入力します。この例では `kanagawa` を継承し、Neovim の `Normal` ハイライトグループで本文の文字色と背景色を指定します。

```json
{
  "name": "ocean",
  "extends": "kanagawa",
  "highlights": {
    "Normal": {"fg": "#DADCEA", "bg": "#00172E"}
  }
}
```

JSON テーマの利用に Neovim は不要です。使用中のテーマや親テーマの JSON ファイルを編集すると、Hoshi が自動で再読み込みします。詳しくは[テーマガイド](docs/theme.md)をご覧ください。

## プロバイダー

| 種別 | バックエンド |
|------|-------------|
| **デフォルト** | AWS Bedrock（SSO / Profile / IAM） |
| **OpenAI 互換** | Anthropic · OpenAI · Gemini · DeepSeek · OpenRouter · Groq · Mistral · xAI · Moonshot · Together · Fireworks · Cerebras · NVIDIA · SiliconFlow · DashScope · Z.AI · Ollama |
| **ローカル推論** | Intel NPU（OpenVINO GenAI） |

環境変数で自動認識（例: `ANTHROPIC_API_KEY`、`OPENAI_API_KEY`）。
詳細は **[設定ドキュメント](docs/configuration.md)** を参照。

## 設定

| パス | フォーマット | 用途 |
|------|-------------|------|
| `~/.config/hoshi/settings.json` | JSON | `hoshi.ui.theme` などのユーザー設定 |
| `~/.config/hoshi/themes/*.json` | JSON | カスタムテーマ |
| `~/.config/hoshi/config.toml` | TOML | ユーザー設定 |
| `~/.pi/agent/settings.json` | JSON | Pi 互換設定 |
| `.pi/settings.json` | JSON | プロジェクト設定 |
| `~/.local/state/hoshi/runtime-preferences.json` | JSON | ランタイム設定（自動保存） |

サンプル: [config.example.toml](config.example.toml) · [settings.example.json](settings.example.json)

## リリース

`main` へのプッシュ → テスト → 6 プラットフォームバイナリ + プラグインパッケージのビルド → Release 自動作成。
手動 `workflow_dispatch` で bump タイプの選択も可能。

## ドキュメント

| ドキュメント | 内容 |
|-------------|------|
| [設定リファレンス](docs/configuration.md) | 全設定項目の説明 |
| [ツールモード](docs/harness.md) | セキュリティ境界と権限 |
| [プラグインシステム](docs/plugins.md) | インストール・パッケージ・管理 |
| [ターミナル交互](docs/terminal-interaction.md) | 交互仕様・タブホスト・タスクキュー |
| [ツール活動表示](docs/tool-activity-design.md) | 出力と展開ルール |
| [セッション互換性](docs/session-compatibility.md) | Pi JSONL 互換 |
| [カラーテーマ](docs/theme.md) | テーマ一覧 |

---

<div align="center">

[English](README.en.md) · [日本語](README.ja.md) · [中文](README.md)

</div>