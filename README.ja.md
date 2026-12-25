<div align="center">

<h1>hoshi</h1>

<strong>クロスプラットフォーム ターミナル AI チャットツール</strong>

Linux · macOS · Windows

[![Release](https://img.shields.io/github/v/release/iamcheyan/hoshi)](https://github.com/iamcheyan/hoshi/releases)
[![Go](https://img.shields.io/badge/Go-1.26-00ADD8?logo=go&logoColor=white)](go.mod)
[![License](https://img.shields.io/badge/License-MIT-blue)](LICENSE)

[インストール](#インストール) · [クイックスタート](#クイックスタート) · [機能](#機能) · [コマンド](#コマンド) · [ドキュメント](#ドキュメント)

</div>

起動すると即座に入力欄に入り、Markdown をストリーミングレンダリングし、ステータスバーに使用量とコストをリアルタイム表示します。AWS Bedrock、OpenAI 互換 API（ローカル Ollama 含む）、Anthropic ネイティブプロトコル、Intel NPU ローカル推論に対応しています。

## 実験的機能

### Codex サブスクリプション

`hoshi auth codex login` を実行するか、ターミナルの NORMAL で `:login` と入力してログインし、`:model` から Codex を選択します。`hoshi --provider openai-codex --model <モデル ID>` で直接起動することもできます。

`hoshi auth codex status` でログイン状態を確認し、`hoshi auth codex logout` で Hoshi 独自の認証情報を削除できます。プロキシや他 CLI の認証情報のインポートは不要です。

> 実アカウントでの検証は未完了です。サブスクリプションの資格とモデルの利用可否は OpenAI に依存します。詳細は [Codex OAuth](docs/codex-oauth.md) を参照してください。

### xAI サブスクリプション

`hoshi auth xai login` を実行するか `:login xai` と入力し、`:model` から xAI を選択するか、`--provider xai-oauth --model <モデル ID>` で起動します。`hoshi auth xai status` と `hoshi auth xai logout` で認証情報を管理できます。プロキシは不要です。

> 実アカウントでの検証は未完了です。アカウントの資格とモデルの利用可否は xAI に依存します。詳細は [xAI OAuth](docs/xai-oauth.md) を参照してください。

## 閲覧モード

ターミナル（CLI）はデフォルトで NORMAL モードに入り、Vim スタイルのキーで会話を閲覧できます：

- `h/j/k/l` — 基本移動
- `g/G` — 先頭/末尾へジャンプ
- `/` — 下方向検索、`?` — 上方向検索
- `n` / `N` — 同方向/逆方向の次のマッチを検索

`:` で[コマンドモード](docs/command-mode.md)に入り、`:model` と入力して Enter でモデルを切り替えられます。Space でコマンドメニューを開きます。Web チャットではこれらのターミナルモードは使用されません。

Enter、`i`、または入力領域をクリックすると INSERT モードに入ります。`/` と `:` はそのまま送信され、`/skill:` で始まるスキル呼び出しのみ例外です。Esc で NORMAL に戻り、ドラフトは保持されます。

INSERT モードでは `Alt+Z` で入力ボックスの展開・折りたたみができます。長いドラフトは入力領域でマウスホイールによりスクロール可能で、右側にスクロールバーが表示されます。生成中もこれらの操作が使えます。`Ctrl+A/E`で行頭・行末に移動し、`Ctrl+C` は元のドラフトクリアまたは中断の動作を維持します。末尾までスクロールしても最新コンテンツの追従が回復するだけで、モードは切り替わりません。

 その他のキー操作は [モーダルインタラクション](docs/modal-interaction.md) と [Vim セッション閲覧ガイド](https://hoshi.iamcheyan.com/vim.html) を参照してください。

## HX90 実測 · Qwen4

Hoshi と Pi 1.4.0 は同じ MacBook M1 Max 上の mlx-community/Qwen4-35B-A3B-6bit を呼び出します。各タスクを3回実行し、クライアントの順序を交互に入れ替えます。両者とも同じシステムプロンプトとユーザプロンプトを使用し、思考・ツール・履歴を無効化し、出力上限を 8192 トークンに設定しています。

表の値は Hoshi / Pi の順で、3回の中央値です。

| タスク | 入力トークン | 出力トークン | 所要時間（秒） | エンドツーエンド出力 tok/s |
| --- | ---: | ---: | ---: | ---: |
| 日常対話 | 57 / 75 | 69 / 75 | 1.72 / 2.15 | 39.46 / 34.86 |
| ドキュメント解説 | 84 / 102 | 127 / 167 | 2.37 / 3.58 | 55.59 / 45.62 |
| コード解説 | 92 / 110 | 212 / 303 | 3.54 / 4.54 | 61.70 / 66.70 |

このテストでは、Hoshi は毎回 18 トークン少ない入力を使用し、3つのタスクすべてで中央値の所要時間が短くなりました。回答の長さにも差があり、コード解説では Pi のエンドツーエンド出力速度の方が高速です。エンドツーエンド速度は、各リクエストの出力トークン数をコマンド全体の実行時間で割った値で、プロセス起動とネットワーク時間を含みます。ファーストトークンの遅延は比較していません。

<details>
<summary>再現プロンプトとクライアント設定</summary>

システムプロンプト：Answer in Chinese. Use at most five lines. Use the supplied context and do not call tools.

- 日常対話：夜空が黒い理由を2文で説明してください。
- ドキュメント解説：このマニュアルを3つの要点で説明してください：サービスは 127.0.0.1 のみでリッスンし、Tailscale Serve がテールネット限定の HTTPS アクセスを提供する。
- コード解説：この Go 関数が呼び出し元のスライスの長さやバックエンド配列を変更するかを説明し、バックエンド配列を分離する最小の修正を提示してください。func add(s []int, v int) []int { return append(s, v) }

この速度測定には当時のビルドとパラメータを使用しています。Hoshi は `--prompt --no-history --thinking off --max-input-tokens 6000 --max-output-tokens 8192` を使用し、6000 の入力予算はこのビルドでファイル読み取りツールを登録するしきい値より低いです。Pi は `--print --mode json --no-session --no-tools --no-extensions --no-mcp --no-skills --no-prompt-templates --no-context-files --offline --thinking off` を使用し、モデルの maxTokens は 8192 です。

</details>

## 応答を待つ

インタラクティブターミナルでメッセージを送信すると、本文の待機が約 120 メモリ経過すると「応答を生成中…」アニメーションが表示されます。最初の非空白本文が届くと、アニメーションがクリアされ、その場で Markdown プレビューに切り替わります。`--stream=false` を使用する場合、アニメーションは完全な応答が返るまで続きます。待機中に Ctrl+C で中断でき、エラーや中断時にアニメーションはクリアされます。

`NO_COLOR=1` ではアニメーションが引き続き表示されます。出力のリダイレクトや `TERM=dumb` の場合はプレーンテキストが出力されます。バックエンドが使用量を提供する場合、応答の末尾にリクエスト全体の平均出力速度（最初の本文を待つ時間を含む）が表示されます。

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

v0.0.44 以前からのアップグレード：まず [v0.0.45](https://github.com/iamcheyan/hoshi/releases/tag/v0.0.45) 経由で Hoshi をインストールし、その後 `hoshi update` を実行してください。v0.0.45 は旧アセット名から Hoshi アセット名への移行リリースです。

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

初回起動時にモデルが未設定の場合、対話式選択メニューが表示されます。チャット内で `:model` と入力すればいつでも切り替え可能です。

### 起動診断ログの収集

`hoshi --debug-startup --provider openai --model qwen2.5:1.5b` のように、`--debug-startup` をほかのオプションより前に指定してください。問題を再現して終了するか、起動エラーを待ちます。端末の表示が復元されると、`Hoshi startup logs:` に続いて保存先が表示されます。

端末を閉じた場合は、Hoshi の状態ディレクトリにある `diagnostics/run-*` を作成時刻で探せます。状態ディレクトリは通常 `~/.local/state/hoshi`（Windows ではユーザーディレクトリ内の `.local\state\hoshi`）です。絶対パスの `XDG_STATE_HOME` を指定した場合はその配下の `hoshi`、既存の環境では旧名の `hanashi` が使われることもあります。

報告には該当するディレクトリの `.log` ファイルを添付してください。フロントエンド、新しく起動した共有ホスト、タブの子プロセスがそれぞれ、起動時間、接続待ち、ロック、エラー分類、終了を記録します。起動済みの共有ホストに接続した場合、今回のディレクトリに記録されるのはフロントエンドで、共有ホストは起動時の設定を使い続けます。ログには現在のユーザーだけがアクセスでき、プロンプト、会話内容、環境変数の値、認証情報、エラーの原文、個人のパスは記録されません。ログの作成や書き込みに失敗しても起動は続行されます。

## 機能

| | | |
|---|---|---|
| **ワークスペースタブ** | 対話フルスクリーン端末で履歴が有効・モデル設定済み・個別セッションや位置引数未指定のときマルチタブホストを起動。`--no-tabs` で単一セッション UI に戻せます。タブを閉じても非表示になるだけでプロセスはバックグラウンドで継続します |
| **ツールモード** | `chat`（チャットのみ）· `readonly`（デフォルト: ls / find / grep / read）· `full`（+ write / edit / shell） |
| **コスト追跡** | トークン単位課金、キャッシュヒット率、コンテキスト占有率、累計金額 |
| **ストリーミング Markdown** | 生成しながら整形、履歴は元のフォーマットを保持 |
| **閲覧モード** | NORMAL で Vim スタイルの会話閲覧（`h/j/k/l`、`g/G`） |
| **タスクキュー** | 生成中も入力を継続でき、キュー内のメッセージはツール境界で自動挿入（割り込み / 後続のタイミング） |
| **セッション永続化** | Pi v3 JSONL、ブランチ・fork・`:history` 検索と復元 |
| **Web チャット** | `Space w` または `:web start` でローカルのバックグラウンドサービスを起動。`:web status` でアドレスを確認し、`:web stop` で停止。全ワークスペースの会話を一覧に表示し、開くと所属ディレクトリを確認できます。ツールは使用しません。 |
| **プロバイダー自動検出** | 環境変数の API Key を自動認識、モデルリストを並行取得 |
| **Web 検索** | Tavily · Brave · SearXNG |
| **自動アップデート** | `hoshi update` または `:update`、SHA-256 検証 |

### キー操作

| キー | 動作 |
|------|------|
| `Esc` | INSERT から NORMAL に戻る、またはポップアップを閉じる；生成を中断しない |
| `Ctrl+C` | 生成を中断；空の入力欄で2回押すと終了 |
| `Enter` | 送信；生成中はキューに追加 |
| `/` · `@ファイル` | コマンド補完 · ローカルファイル添付（テキスト / PNG / JPEG、≤ 16 MiB） |
| `Alt+N` · `Alt+F` | タブ：新規タブを作成 · 現在のタブを分岐 |
| `Alt+T` · `Alt+Left/Right` | タブ：タブ一覧を開閉（非表示タブも含み Enter/クリックで再開）· 開いているタブを切替 |
| `Alt+W` · `Alt+D` | タブ：現在のタブを非表示（バックグラウンド実行は継続）· 分岐ベースとの差分を表示 |
| `Alt+S` · `Alt+R` · `Alt+Q` | タブ：現在のタブのプロセスを停止 · 再試行/再起動 · タブホストを終了 |
| 上部バーのマウス操作 | 左メニューで一覧開閉、タブクリックで切替、アクティブ/ホバー中の閉じるアイコンで非表示、右端 `+` で新規タブ |

## コマンド

| コマンド | 説明 |
|----------|------|
| `:model` | モデルの選択・ダウンロード（Ollama 自動検出対応） |
| `:think on\|off\|auto` | 推論モード（デフォルト off） |
| `:style brief\|normal\|detailed` | 回答スタイル（`chat-only` は `--style` 経由のみ） |
| `:harness chat\|readonly\|full` | ツール権限 |
| `:queue` | キューメッセージの管理（`steer` / `later` / `drop` / `clear`） |
| `:session` · `:history` | セッション情報 · 会話の検索と復元 |
| `:new` · `:fork` · `:tree` | 新規セッション · ブランチ · ブランチ切替 |
| `:tabnew` · `:tabfork [タスク]` · `:tabs` · `:tabclose` · `:tabdiff` | タブモード：新規タブ · 分岐（任意タスク指定可）· タブ一覧 · 非表示 · タブ差分表示 |
| `:compact [force]` | 会話履歴を要約。全履歴が保持される場合は [force](docs/configuration.md#context-compaction) で保持範囲を縮小 |
| `:tokens` · `:changes` | トークン使用量 · 今ターンファイル変更 |
| `:export` · `:update` · `:lang` | エクスポート · アップデート · 言語 |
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
詳細は **[設定ドキュメント](docs/configuration.md)** を参照してください。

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
手動 `workflow_dispatch` で bump タイプの選択も可能です。

## ドキュメント

| ドキュメント | 内容 |
|-------------|------|
| [設定リファレンス](docs/configuration.md) | 全設定項目の説明 |
| [ツールモード](docs/harness.md) | セキュリティ境界と権限 |
| [ターミナル交互](docs/terminal-interaction.md) | 交互仕様・タブホスト・タスクキュー |
| [ツール活動表示](docs/tool-activity-design.md) | 出力と展開ルール |
| [セッション互換性](docs/session-compatibility.md) | Pi JSONL 互換 |
| [カラーテーマ](docs/theme.md) | テーマ一覧 |

---

<div align="center">

[English](README.en.md) · [日本語](README.ja.md) · [中文](README.md)

</div>