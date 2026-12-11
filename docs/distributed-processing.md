# 分散実行ガイド（Distributed Processing）

AHC Plaza は Tailscale・LAN・WireGuard・VPS など、HTTP で到達可能な任意の計算資源（`local` + `http` ワーカー）へテストケースを分散実行できます。通常の Run および Optuna チューニングの各 Trial で利用できます。

## 1. クイックスタート（GUI 自動セットアップ）

1. `ahc-plaza gui` を起動し、ヘッダーの **「計算資源」** タブを開きます。
2. **SSH 接続先**（例：`user@100.80.12.34` または `~/.ssh/config` のホスト名。Tailscale 利用環境ではオンライン端末候補が表示されます）を入力して **「セットアップ」** をクリックします。
3. SSH パスワードや `sudo` パスワードが要求された場合は、画面に表示される入力欄から入力して続行します（パスワードはメモリ上でのみ使用し、保存されません）。
4. リモート環境の診断 → Docker コンテナ（またはネイティブ）の構築・起動 → HTTP 疎通テスト → 並列実効ベンチマーク計測 → `~/.config/ahc-plaza/workers.toml` への自動登録まで完了します。
5. **「実行」** タブの実行先から **「分散実行（ローカル＋リモート）」** または **「分散実行（リモートのみ）」** を選んで実行します。

親機とワーカーは Linux の amd64 と arm64 を組み合わせて使えます。リリース版と `make install-local` でインストールした親機は、CPU が異なる接続先に同じバージョンのワーカーを自動で転送します。競技用ディレクトリからそのままセットアップできます。

### Optuna のチューニングで使う

「チューニング」→「新しいチューニング」の **「ケースの実行先」** で、使うワーカーにチェックを入れます。リモートだけで評価したいときは「ローカル」を外します。選択肢には「計算資源」で有効にしたワーカーが表示されます。

親機で Optuna がパラメータ候補を決め、選んだ実行先がデフォルト値と各候補のテストケースを分担します。リモート専用ならソルバーのコンパイラと pahcer はワーカー側で使用します。Study は参加ワーカー、ローカルの参加有無、割り当て方式、時間補正を保存します。

ワーカーの接続先、スレッド設定、速度係数は各評価の前に開始時の値と照合します。変更した場合は元に戻して再開するか、新しい Study を作成してください。認証トークンは更新できます。旧版でリモート計算資源の登録設定を記録していない Study は、新しい Study で探索を続けてください。

基準評価では各ワーカーのコンパイラ、pahcer、実効スレッド数を記録します。ツールの更新後に環境の違いが表示されたら、元の環境に戻して再開するか、更新後の環境で新しい Study を作成してください。旧ワーカーでビルド環境を確認できない場合は、ワーカーを更新してから開始してください。

## 2. CLI コマンド

### 自動セットアップ・管理（親機側）
```sh
# SSH で自動セットアップ（必要時は端末からパスワード入力）
ahc-plaza workers setup user@100.80.12.34 --mode auto

# 登録済みワーカーの確認・テスト・並列ベンチマーク
ahc-plaza workers list
ahc-plaza workers test
ahc-plaza workers benchmark

# 分散実行
ahc-plaza run --solver solver/main.cpp --input-dir ahc-plaza/inputs/in --distributed
ahc-plaza run --solver solver/main.cpp --input-dir ahc-plaza/inputs/in --distributed --no-local --time-scaling

# Optuna の各候補を有効なリモートワーカーだけで評価
# ワーカーを絞るには workers list で確認した ID を --workers ID1,ID2 で指定
ahc-plaza tune start --solver solver/main.cpp --input-dir ahc-plaza/inputs/in --trials 20 --distributed --no-local

# STUDY_ID を開始時に表示された ID に置き換え、同じ実行先で10試行を追加
ahc-plaza tune resume --study STUDY_ID --additional-trials 10

# リモートワーカーの停止・削除（アンインストール）
ahc-plaza workers uninstall <worker-id> --remove-data
```

### ワーカーを手動起動する場合（リモート側）
```sh
# ホスト直接起動（初回に認証トークンを自動生成・永続化し、接続文字列を出力）
ahc-plaza worker serve --listen 0.0.0.0:9090

# Docker Compose を使う場合（docker/worker/ に ahc-plaza バイナリを配置して起動）
cd docker/worker && docker compose up -d
```

出力された `ahc-worker://...` 接続文字列を GUI の「起動済みワーカーを手動登録」または `ahc-plaza workers add "ahc-worker://..."` に貼り付けるだけで登録できます。

## 3. 異種スペック混在時の対策

### 決定的割り当て（デフォルト）
各ノードで設定スレッド数同時負荷時の並列実効ベンチマークを計測し、スループット重み（`threads × speed_factor`）に応じて `seed 0..N-1` を決定的に固定配分します。
同じノード構成であれば Run A / Run B や Optuna の全 Trial で**同じケースが常に同じ計算資源に割り当てられる**ため、ペア比較のマシン性能差ノイズを抑えられます。比較画面では異なる計算資源で実行されたケースがある場合に警告を表示します。

決定的割り当ての Study は、担当ワーカーが停止した時点で評価を中断します。ワーカーを復旧して追加試行数を 0 のまま再開すると、同じ候補を元の割り当てで評価します。

### 速度比による時間スケーリング（オプション）
「時間スケーリング」を有効にすると、基準マシン（ローカル = `1.00`）に対する相対速度係数 `speed_factor` に応じて、各ケースのタイムアウトと環境変数を自動補正します（安全のため倍率は `0.25x`〜`4.00x` の範囲に制限）。

ソルバー実行時に渡される環境変数：
- `AHC_PLAZA_TIME_SCALE`：制限時間の推奨倍率（例：`speed_factor = 0.5` のマシンでは `2.000000`）
- `AHC_PLAZA_TIME_LIMIT_MS`：補正後の制限時間（ミリ秒）
- `AHC_PLAZA_BASE_TIME_LIMIT_MS`：元の制限時間（ミリ秒）
- `AHC_PLAZA_SPEED_FACTOR`：この計算資源の速度係数
- `AHC_PLAZA_WORKER_NAME`：実行ワーカー名

C++ ソルバー側の対応例：
```cpp
double time_limit_sec = 1.9;
if (const char* s = std::getenv("AHC_PLAZA_TIME_SCALE")) {
    time_limit_sec *= std::atof(s);
}
```
