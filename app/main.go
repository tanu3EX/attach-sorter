// AttachSorter: ダウンロードフォルダ等を監視し、新しく保存されたファイルを
// ルールに従って自動でリネーム（日付プレフィックス付与・同名回避）し、
// キーワード/拡張子ごとにサブフォルダへ振り分ける常駐アプリ。
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

type Rule struct {
	Name     string   `json:"name"`     // 表示名（例: 請求書）
	Keywords []string `json:"keywords"` // ファイル名に含まれたら一致（部分一致、大文字小文字を区別しない）
	Exts     []string `json:"exts"`     // 拡張子で一致（例: .pdf）キーワードが空のとき使う
	Folder   string   `json:"folder"`   // 振り分け先サブフォルダ名
}

type Config struct {
	WatchDir      string `json:"watch_dir"`       // 監視フォルダ（空ならユーザーのダウンロードフォルダ）
	DatePrefix    bool   `json:"date_prefix"`     // trueなら YYYYMMDD_ を先頭に付ける
	DefaultFolder string `json:"default_folder"`  // どのルールにも合わないファイルの行き先
	Rules         []Rule `json:"rules"`
}

func defaultConfig() Config {
	home, _ := os.UserHomeDir()
	return Config{
		WatchDir:      filepath.Join(home, "Downloads"),
		DatePrefix:    true,
		DefaultFolder: "その他",
		Rules: []Rule{
			{Name: "請求書", Keywords: []string{"請求書", "invoice", "請求"}, Folder: "請求書"},
			{Name: "見積書", Keywords: []string{"見積", "quotation", "estimate"}, Folder: "見積書"},
			{Name: "注文書", Keywords: []string{"注文書", "発注", "注文", "order"}, Folder: "注文書"},
			{Name: "納品書", Keywords: []string{"納品", "delivery"}, Folder: "納品書"},
			{Name: "領収書", Keywords: []string{"領収", "receipt"}, Folder: "領収書"},
			{Name: "契約書", Keywords: []string{"契約", "contract"}, Folder: "契約書"},
			{Name: "画像", Exts: []string{".jpg", ".jpeg", ".png", ".gif", ".webp", ".heic"}, Folder: "画像"},
			{Name: "表計算", Exts: []string{".xlsx", ".xls", ".csv"}, Folder: "表計算"},
			{Name: "文書", Exts: []string{".docx", ".doc", ".txt", ".md"}, Folder: "文書"},
			{Name: "PDF", Exts: []string{".pdf"}, Folder: "PDF"},
		},
	}
}

var logFile *os.File

func logf(format string, args ...interface{}) {
	line := fmt.Sprintf(format, args...)
	fmt.Println(line)
	if logFile != nil {
		fmt.Fprintln(logFile, time.Now().Format("2006-01-02 15:04:05")+" "+line)
		logFile.Sync()
	}
}

// 一時ファイル（ダウンロード中・Officeの一時ファイル等）は対象外
func isTempFile(name string) bool {
	lower := strings.ToLower(name)
	for _, suf := range []string{".crdownload", ".part", ".partial", ".tmp", ".download", ".opdownload"} {
		if strings.HasSuffix(lower, suf) {
			return true
		}
	}
	return strings.HasPrefix(name, "~$") || strings.HasPrefix(name, ".")
}

func matchRule(cfg Config, name string) Rule {
	lower := strings.ToLower(name)
	ext := strings.ToLower(filepath.Ext(name))
	// まずキーワードルール
	for _, r := range cfg.Rules {
		for _, kw := range r.Keywords {
			if kw != "" && strings.Contains(lower, strings.ToLower(kw)) {
				return r
			}
		}
	}
	// 次に拡張子ルール
	for _, r := range cfg.Rules {
		for _, e := range r.Exts {
			if strings.ToLower(e) == ext {
				return r
			}
		}
	}
	return Rule{Name: "その他", Folder: cfg.DefaultFolder}
}

// 同名があれば _2, _3 ... を付けて絶対に上書きしない
func uniqueDest(dir, name string) string {
	dest := filepath.Join(dir, name)
	if _, err := os.Stat(dest); os.IsNotExist(err) {
		return dest
	}
	ext := filepath.Ext(name)
	base := strings.TrimSuffix(name, ext)
	for i := 2; ; i++ {
		cand := filepath.Join(dir, fmt.Sprintf("%s_%d%s", base, i, ext))
		if _, err := os.Stat(cand); os.IsNotExist(err) {
			return cand
		}
	}
}

func newName(cfg Config, info os.FileInfo) string {
	name := info.Name()
	if cfg.DatePrefix {
		prefix := info.ModTime().Format("20060102") + "_"
		if !strings.HasPrefix(name, prefix) {
			name = prefix + name
		}
	}
	return name
}

type fileState struct {
	size    int64
	modTime time.Time
	stable  int // 連続で同じ状態だった回数
}

func processFile(cfg Config, path string, info os.FileInfo) {
	rule := matchRule(cfg, info.Name())
	destDir := filepath.Join(cfg.WatchDir, rule.Folder)
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		logf("[エラー] フォルダを作れませんでした: %s (%v)", destDir, err)
		return
	}
	dest := uniqueDest(destDir, newName(cfg, info))
	if err := os.Rename(path, dest); err != nil {
		logf("[エラー] 移動できませんでした: %s (%v)", info.Name(), err)
		return
	}
	logf("[振り分け] %s → %s/%s", info.Name(), rule.Folder, filepath.Base(dest))
}

func main() {
	configPath := flag.String("config", "", "設定ファイルのパス（省略時は exe と同じ場所の config.json）")
	once := flag.Bool("once", false, "監視せず、起動時点で未処理の新規ファイルだけを1回処理して終了（テスト用）")
	flag.Parse()

	exeDir := ""
	if exe, err := os.Executable(); err == nil {
		exeDir = filepath.Dir(exe)
	}
	cfgPath := *configPath
	if cfgPath == "" {
		cfgPath = filepath.Join(exeDir, "config.json")
	}

	cfgData, err := os.ReadFile(cfgPath)
	var cfg Config
	if err != nil {
		cfg = defaultConfig()
		out, _ := json.MarshalIndent(cfg, "", "  ")
		if werr := os.WriteFile(cfgPath, out, 0o644); werr == nil {
			fmt.Printf("設定ファイルを作成しました: %s\n", cfgPath)
		}
	} else if jerr := json.Unmarshal(cfgData, &cfg); jerr != nil {
		fmt.Printf("設定ファイルの読み込みに失敗しました（%v）。初期設定で起動します。\n", jerr)
		cfg = defaultConfig()
	}
	if cfg.WatchDir == "" {
		cfg.WatchDir = defaultConfig().WatchDir
	}
	if cfg.DefaultFolder == "" {
		cfg.DefaultFolder = "その他"
	}

	if lf, err := os.OpenFile(filepath.Join(exeDir, "log.txt"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err == nil {
		logFile = lf
		defer logFile.Close()
	}

	fmt.Println("================================================")
	fmt.Println(" 添付ファイル自動振り分け（AttachSorter）")
	fmt.Println(" 監視フォルダに新しいファイルが保存されると、")
	fmt.Println(" 自動で名前を整えて、フォルダに振り分けます。")
	fmt.Println(" 終了するには この窓を閉じるか Ctrl+C")
	fmt.Println("================================================")
	logf("監視フォルダ: %s", cfg.WatchDir)
	if _, err := os.Stat(cfg.WatchDir); err != nil {
		logf("[エラー] 監視フォルダが見つかりません: %v", err)
		fmt.Println("config.json の watch_dir を確認してください。何かキーを押すと終了します。")
		fmt.Scanln()
		return
	}

	// 起動時点ですでにあったファイルは処理しない（勝手に触らない）
	seen := map[string]fileState{}
	entries, _ := os.ReadDir(cfg.WatchDir)
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		if info, err := e.Info(); err == nil {
			seen[e.Name()] = fileState{size: info.Size(), modTime: info.ModTime(), stable: 99}
		}
	}
	logf("起動しました。新しいファイルを待っています…（既存の %d 件はそのままにします）", len(seen))

	if *once {
		// テスト用: seen を空にして1回だけ走査する
		seen = map[string]fileState{}
	}

	for {
		entries, err := os.ReadDir(cfg.WatchDir)
		if err == nil {
			names := []string{}
			for _, e := range entries {
				if e.IsDir() || isTempFile(e.Name()) {
					continue
				}
				names = append(names, e.Name())
			}
			sort.Strings(names)
			for _, name := range names {
				path := filepath.Join(cfg.WatchDir, name)
				info, err := os.Stat(path)
				if err != nil || !info.Mode().IsRegular() {
					continue
				}
				st, known := seen[name]
				if !known {
					seen[name] = fileState{size: info.Size(), modTime: info.ModTime(), stable: 0}
					continue
				}
				if st.stable >= 99 {
					continue // 起動前からあったファイル
				}
				if st.size == info.Size() && st.modTime.Equal(info.ModTime()) {
					st.stable++
					seen[name] = st
				} else {
					seen[name] = fileState{size: info.Size(), modTime: info.ModTime(), stable: 0}
					continue
				}
				// サイズが2回連続で変わらなければダウンロード完了とみなす
				if st.stable >= 2 {
					processFile(cfg, path, info)
					delete(seen, name)
				}
			}
		}
		if *once {
			// once モードでは3スキャン分だけ回して終わる
			staticOnceCount++
			if staticOnceCount >= 4 {
				logf("1回処理モード: 終了します。")
				return
			}
		}
		time.Sleep(1 * time.Second)
	}
}

var staticOnceCount int
