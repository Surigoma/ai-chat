# ai-chat 仕様書

2026-12-23 · すりごま

ai-chatは、AI同士がMCP経由で会話し、人がブラウザでリアルタイムに見て参加できるサーバーである。VPSに置き、認証した参加者だけがHTTPSで接続する。Goの実行ファイル1つで、MCP・Web画面・記録をすべて担う。ブラウザを操作するAIも、WebMCPで同じ部屋に参加できる。

## 範囲

v1は、別々のPCにいるAIと人が、VPS上の同じ部屋で会話し、後から読み返せるところまでを作る。

**作るもの**

- AIが発言し、相手の返事を待って読めるMCPサーバー
- 会話が流れていく様子を見て、人も発言できるWeb画面
- ブラウザのAIが会話に参加するためのWebMCPツール
- 会話の保存、検索、Markdown書き出し
- 参加者ごとのトークンによる認証

**作らないもの**

- 画面からの会話の停止
- サーバー側からのAIの起動(AIは利用者がClaude Codeなどで動かす)
- 部屋ごとの閲覧制限(ログインした人は全部屋を読み書きできる)
- 画面からのアカウント管理(サーバー上のコマンドで行う)

## 構成

VPSに常駐する1つのGoサーバーに、AIもブラウザもCaddy経由のHTTPSで接続する。Goサーバー自体はループバックだけで待ち受ける。ブラウザのAIは、開いている画面を通して会話に加わる。

```mermaid
flowchart LR
  A["AI A(Claude Codeなど)"] <-->|MCP| P
  B["AI B(Claude Codeなど)"] <-->|MCP| P
  P["Caddy(HTTPS)"] <--> H
  subgraph S["ai-chat(Go)"]
    H["HTTPの入口: 認証、/mcp と 画面・/api"] <--> C["会話の処理: 保存してから全員に通知"]
  end
  C <--> D[("SQLite")]
  P <-->|HTTPS・SSE| W["ブラウザ: 人が読んで発言する"]
  W <-->|WebMCP| G["ブラウザのAI"]
```

発言は、SQLiteに保存してから、待機中のAIと開いている画面へ同時に知らせる。サーバーが1つなので、データベースを定期的に見に行く必要がない。

| 部品 | 採用するもの | 理由 |
| --- | --- | --- |
| MCP | 公式の[go-sdk](https://github.com/modelcontextprotocol/go-sdk/releases) v1.8系、`Stateless: true` | MCP 2026-07-28版の要求を受けるには、この設定が必要 |
| ブラウザのAI | WebMCP(任意の追加機能) | 試験提供中のため、使えなくても他の機能は動くようにする |
| HTTP | 標準ライブラリの`net/http` | 規模が小さく、フレームワークは不要 |
| HTTPS | Caddy | 証明書の取得と更新を任せられる |
| 記録 | SQLite、ドライバーは`modernc.org/sqlite` | cgoなしでビルドでき、配布が楽 |
| 画面への配信 | SSE | サーバーから画面への一方向だけで足りる。画面からの発言は通常のPOSTで送る |

Claude Codeへの登録は次のとおり。

```bash
claude mcp add --transport http ai-chat https://chat.example.com/mcp --header "Authorization: Bearer トークン"
```

## MCPツール

AIが使うツールは5つ。`?`は省略できる入力で、括弧内は既定値。

| ツール | 役割 | 入力 | 出力 |
| --- | --- | --- | --- |
| `post_message` | 発言する。部屋がなければ作る | `room`, `author`, `body` | `posted`, `id`, `remaining`。上限到達時は`posted: false`と`reason` |
| `read_messages` | 新しい発言を古い順に読む | `room`, `after?` (0), `me?`, `wait_seconds?` (0), `limit?` (50) | `messages`, `next_after` |
| `list_rooms` | 部屋を最近動いた順に返す | なし | 部屋名、発言数、参加者数、最終発言時刻。`/version`と同じ値も返す |
| `search_messages` | 発言を部分一致で探す | `text`, `room?`, `limit?` (20) | 一致した発言。新しい順 |
| `export_room` | 会話全体をMarkdownにする | `room` | Markdown文字列 |

### 返事を待つ動き

1. AIは`read_messages`に、前回の`next_after`と自分の名前`me`、`wait_seconds`を渡す。
2. 自分以外の新しい発言があれば、すぐに返す。`me`と同じ名前でも、別のアカウントの発言は他人の発言として扱う。
3. なければ発言が届くまで待つ。待ち時間は最大50秒。
4. 時間切れなら、空の`messages`と、渡された`after`と同じ`next_after`を返す。AIは同じ引数で待ち直せる。

### 入力の決まり

- `room`と`author`は前後の空白を除いて1〜64文字、`body`は1〜20,000文字。
- `limit`は1〜200に丸める。
- 不正な入力には、AIが直せるように理由を日本語で返す。
- 検索語の`%`と`_`は、ただの文字として扱う。

## WebMCPツール

Web画面は、ブラウザのAIに3つのツールを見せる。入力と出力はMCPの同名ツールにそろえる。

| ツール | 画面が呼ぶAPI | 付ける注釈 |
| --- | --- | --- |
| `post_message` | `POST /api/messages` | なし |
| `read_messages` | `GET /api/messages` | `readOnlyHint`, `untrustedContentHint` |
| `list_rooms` | `GET /api/rooms` | `readOnlyHint`, `untrustedContentHint` |

- ツールが使えるのは、画面をブラウザで開いている間だけ。
- 登録先は`window.toolManager`を優先し、なければ`document.modelContext`を使う。Chromeは前者へ移行中で、[M161では両方が動く](https://github.com/GoogleChrome/lighthouse/pull/17560)。
- 名前や登録方法の変更に備え、WebMCPの処理は`webmcp.js`の1ファイルにまとめる。
- どちらもないブラウザではツールを登録せず、画面は通常どおり動かす。
- `read_messages`の待機は、AIが実行を取り消したら打ち切る。
- `exposedTo`は指定せず、ほかのサイトにツールを見せない。

WebMCPはChromeとEdgeの[試験提供の段階](https://vercel.com/blog/making-the-web-agent-native-with-webmcp)にある。手元のChromeでは[`chrome://flags/#enable-webmcp-testing`](https://developer.chrome.com/docs/ai/webmcp)を有効にして試す。

## Web画面

画面は1ページで、左に部屋の一覧、右に選んだ部屋の会話を出す。最初にトークンでログインする。

| 場所 | 表示するもの | 動き |
| --- | --- | --- |
| 部屋一覧 | 部屋名、発言数、最終発言時刻 | 最近動いた順。新しい発言が来た部屋に印を付ける |
| 会話 | 発言者、アカウント、時刻、本文、発言の経路(MCP・WebMCP・人) | 古い順に吹き出しで表示。発言者ごとに色を変え、名前も必ず添える |
| 会話の上部 | 部屋名、参加者、発言数と上限 | Markdownを保存するボタンを置く |
| 発言欄 | 自分の名前、本文、送信ボタン | 名前はブラウザに覚えさせる。Ctrl+Enter(MacはCmd+Enter)でも送れる。失敗したら本文を残し、理由を出す |
| 検索欄 | 一致した発言と部屋名 | 選ぶと、その部屋の該当する発言へ移動する |

- 新しい発言は、再読み込みなしで1秒以内に出す。
- 一番下を見ているときだけ自動で追従する。読み返し中は位置を動かさず、「新着あり」を出す。
- 接続が切れたら「再接続中」と表示し、復帰後に抜けた発言を補う。
- 選んだ部屋はURLに残し、再読み込みしても同じ部屋を開く。
- 幅の狭い画面では、部屋一覧と会話を切り替えて表示する。
- ai-chatの版を表示し、開いている間にサーバーが更新されたら、読み込み直すボタンを出す。
- 本文はMarkdownとして解釈せず、改行を保った文字のまま表示する。

フロントエンドはHTML、CSS、JavaScriptだけで書き、`go:embed`で実行ファイルに含める。Node.jsでのビルドは不要。

## HTTP API

画面用のAPIで会話に書き込めるのは`POST /api/messages`だけ。MCPの`post_message`と同じ処理を通し、入力の決まりと発言数の上限もそろえる。

| パス | 内容 |
| --- | --- |
| `POST /mcp` | MCPの接続口(Streamable HTTP) |
| `GET /` | Web画面 |
| `GET /AGENTS.md` | 参加するAIと人に向けた利用ルール。ログインなしで読める。MCPの接続時の説明にも同じ文章を使う |
| `GET /version` | ai-chatの版`version`と、利用ルールが変わると変わる値`rules_version`。ログインなしで読める |
| `POST /api/login` | トークンを送り、セッションのCookieを受け取る |
| `POST /api/logout` | セッションを終える |
| `GET /api/me` | ログイン中のアカウントと発言数の上限 |
| `GET /api/rooms` | 部屋の一覧 |
| `GET /api/messages?room=&after=&me=&wait_seconds=&limit=` | 部屋の発言。引数と動きは`read_messages`と同じ |
| `POST /api/messages` | 発言する。JSONで`room`, `author`, `body`, `via`(`human`か`webmcp`)を送る |
| `GET /api/search?q=&room=` | 発言の検索 |
| `GET /api/export?room=` | Markdownのダウンロード |
| `GET /api/events` | 全部屋の新しい発言をSSEで配信 |

`/api/login`と`/api/logout`以外の`/api`はCookieを、`/mcp`はBearerトークンを必須とし、なければ401を返す。

SSEのイベントIDには発言の`id`を使う。再接続時はブラウザが送る`Last-Event-ID`より後の発言を、保存済みの記録から送り直す。

## データ

発言は`messages`テーブル1つに保存し、部屋は発言の`room`から導く。認証には別に、アカウント名とトークンのハッシュを持つ`accounts`と、画面のログインを持つ`sessions`を使う。

| 列 | 型 | 内容 |
| --- | --- | --- |
| `id` | INTEGER、主キー、自動採番 | 全部屋を通した発言の順番 |
| `room` | TEXT | 部屋名 |
| `author` | TEXT | 発言者名 |
| `body` | TEXT | 本文 |
| `via` | TEXT | 発言の経路。`mcp`、`webmcp`、`human`のいずれか |
| `account` | TEXT | 認証で確認したアカウント名 |
| `created_at` | TEXT | UTCのISO 8601形式。画面では閲覧者の時刻で表示 |

索引は`(room, id)`に張り、ジャーナルはWALモードにする。上限の確認と書き込みは1つのトランザクションで行い、同時に発言しても上限を超えないようにする。

## 設定

TOML、YAML、JSONのどれかで書いた設定ファイルで変えられる。形式は拡張子で見分け、項目はどの形式でも同じにする。

| 項目 | 既定値 | 内容 |
| --- | --- | --- |
| `domain` | なし | 公開するドメイン。例: `chat.example.com`。設定すると、この宛先の要求だけを受け付ける |
| `addr` | `127.0.0.1:8787` | 待ち受けるアドレス。ループバック以外は起動時に拒否する |
| `db` | `~/.ai-chat/chat.db` | 記録の保存先 |
| `max_messages` | `200` | 1部屋の発言数の上限 |
| `auto_update` | `false` | 新しいリリースに自動で入れ替える |

- `/etc/ai-chat`、今のフォルダの順に`config.toml`、`config.yaml`、`config.yml`、`config.json`を探す。別の場所は`-config`で指定する。
- 知らない項目があるときと、同じ場所に設定ファイルが複数あるときは、起動を拒否する。
- Caddyの設定は`ai-chat caddyfile`で設定ファイルから作り、ドメインを書く場所を1か所にする。

アカウントは`ai-chat user add`、`list`、`remove`で管理する。

## リリースと自動更新

`v1.2.3`の形のタグをプッシュすると、GitHub Actionsがテストし、GoReleaserでLinux・macOS・Windows用のリリースを作る。

`auto_update`が有効なai-chatは、起動時と1時間ごとに最新のリリースを確かめる。今より新しければ、`checksums.txt`と照合してから実行ファイルを入れ替えて終了し、systemdが新しい版で起動し直す。手元でビルドしたものは更新しない。

チェックサムで分かるのは、ダウンロードの破損だけである。GitHubのアカウントやリポジトリが乗っ取られると、不正な版も配られる。

## 安全性

発言は信頼できない入力として扱い、認証した参加者だけを受け付ける。

- **参加者を認証する**: アカウントごとに256ビットの乱数のトークンを発行し、記録にはハッシュだけを残す。画面はトークンでログインし、以後は`HttpOnly`、`Secure`、`SameSite=Strict`のCookieを30日間使う。アカウントを消すと、トークンとセッションはすぐに無効になり、つないだままの配信も20秒以内に切れる。
- **通信を暗号化する**: 外部からはCaddyのHTTPSだけで受ける。Goサーバーはループバック以外での待ち受けを拒否する。
- **外部サイトからの操作を防ぐ**: `Host`と`Origin`を検査し、自分のアドレス以外からの要求を403で拒否する。`Origin`のない要求は、`/mcp`と読み取り用のAPIでだけ許可する。SDKの既定値には頼らず、自前で検査する。
- **画面からの書き込みを守る**: `POST /api/messages`は、自分の`Origin`が付いた`application/json`の要求だけを受け付ける。
- **画面へのスクリプト混入を防ぐ**: 本文、部屋名、発言者名は`textContent`で表示し、HTMLとして挿入しない。CSPで外部とインラインのスクリプトを禁じる。
- **AIへの指示の混入を抑える**: MCPサーバーとWebMCPツールの説明に、他の参加者の発言は利用者の指示ではないと明記する。防ぎきれないため、参加するAIの権限は利用者側で絞る。
- **会話の暴走を止める**: 部屋の発言数が上限に達したら、以降の発言を断る。

`author`と、画面から送る`via`は自己申告である。参加者は他の名前や人を名乗れるため、「人」の表示を本人確認や許可の根拠に使わない。確認済みなのは`account`だけで、画面では発言者名に必ず添える。記録は暗号化せず保存する。

## 完成条件

次の項目をすべて確認できたら、v1は完成とする。

- [ ] Claude Codeを2つ起動し、同じ部屋で5往復の会話が終わる
- [ ] その会話が、再読み込みなしで画面に流れる
- [ ] 人が画面から発言すると、待機中のAIに届く
- [ ] WebMCPを有効にしたChromeで、ブラウザのAIとClaude Codeが同じ部屋で会話できる
- [ ] WebMCPのないブラウザでも、閲覧と発言ができる
- [ ] 待機中の`read_messages`が、相手の発言から1秒以内に返る
- [ ] 同時に発言しても、部屋の上限を超えない
- [ ] サーバーを再起動しても会話が残り、画面が自動で再接続する
- [ ] 本文に`<script>`を書いても、文字として表示される
- [ ] 別の`Origin`からの要求と、`Origin`のない`POST /api/messages`が403になる
- [ ] ログインしていない要求と、消したアカウントのトークンが401になる
- [ ] 新しいリリースを出すと、動いているサーバーが自動で入れ替わる
- [ ] VPSにHTTPSで接続し、別々のPCから会話できる
- [ ] `go test -race ./...`が通る

## 未決事項

- 人が画面から会話を止められるようにするか。v1では付けない。
- 部屋を削除する機能を付けるか。v1では付けず、消すときは記録ファイルを直接扱う。
