package setupwizard

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Defaults carries the starting values presented by the wizard so operators
// can speed through with sensible answers while still being free to tweak them.
// Keeping the struct small matches the Go proverb about simplicity beating
// cleverness: we only hold what the service file needs instead of mirroring
// every CLI flag.
type Defaults struct {
	Port         int
	Domain       string
	NeedCert     bool
	DBType       string
	DBPath       string
	DBConn       string
	PGHost       string
	PGPort       string
	PGUser       string
	PGPassword   string
	PGDatabase   string
	SafecastLive bool
	DataPath string
	DEMPath string
	DEM string
	DEMSet bool `json:"-"`
	ArchivePath  string
	ImportEnable bool
	ImportTGZURL string
	SupportEmail string
}

// colorTheme mirrors the lightweight ANSI palette used in the main package.
// We keep it here instead of reusing an exported type to avoid coupling the
// wizard to CLI formatting internals.
type colorTheme struct {
	Enabled bool
	Accent  string
	Prompt  string
	Success string
	Reset   string
}

// resolveTheme enables colours only when stdout points at a TTY, respecting
// NO_COLOR so automation remains readable. The helper returns a neutral theme
// when ANSI is unsuitable.
func resolveTheme(out io.Writer) colorTheme {
	theme := colorTheme{}
	file, ok := out.(*os.File)
	if !ok {
		return theme
	}
	if os.Getenv("NO_COLOR") != "" {
		return theme
	}
	info, err := file.Stat()
	if err != nil {
		return theme
	}
	if (info.Mode() & os.ModeCharDevice) == 0 {
		return theme
	}

	theme.Enabled = true
	theme.Accent = "\033[38;5;39m"
	theme.Prompt = "\033[38;5;214m"
	theme.Success = "\033[38;5;70m"
	theme.Reset = "\033[0m"
	return theme
}

// Run collects service settings before applying any system changes.
func Run(in io.Reader, out io.Writer, defaults Defaults) error {
	if err := requireAdministrator(); err != nil {
		return err
	}
	platform, err := detectServicePlatform()
	if err != nil {
		return err
	}
	theme := resolveTheme(out)
	reader := &wizardInput{Scanner: bufio.NewScanner(in)}
	fmt.Fprintf(out, "\n%sChicha Isotope Map setup (%s)%s\n", theme.AccentIfEnabled(), platform, theme.ResetIfEnabled())

	answers, err := existingDefaults(defaults)
	if err != nil {
		return err
	}
	answers = enrichDefaults(answers)
outer:
	for {
		defaultPort := answers.Port
		if answers.NeedCert {
			defaultPort = 443
		}
		answers.NeedCert = promptYesNo(reader, out, theme, "Issue HTTPS certificate", answers.NeedCert)
		if answers.NeedCert {
			fmt.Fprintf(out, "%sKeeps 80 and 443 reserved for TLS challenges and traffic.%s\n", theme.AccentIfEnabled(), theme.ResetIfEnabled())
			answers.Domain = promptWithDefault(reader, out, theme, "Domain", defaultOr(answers.Domain, ""))
			answers.Port = 443
		} else {
			answers.Domain = ""
			answers.Port = promptPort(reader, out, theme, "HTTP port", suggestPort(false, answers.Port))
		}

		if answers.Port != defaultPort {
			selected := defaults
			selected.Port, selected.Domain = answers.Port, answers.Domain
			stored, err := existingDefaults(selected)
			if err != nil {
				return err
			}
			stored.Domain, stored.NeedCert = answers.Domain, answers.NeedCert
			answers = enrichDefaults(stored)
		}

		options := availableDBTypes()
		fmt.Fprintf(out, "%sDatabase:%s sqlite/chai store files; pgx is PostgreSQL; clickhouse fits analytics.%s\n", theme.AccentIfEnabled(), theme.ResetIfEnabled(), theme.ResetIfEnabled())
		answers.DBType = promptChoice(reader, out, theme, "Database", options, pickDefault(options, answers.DBType))

		dbPath, dbConn := promptDatabaseConfig(reader, out, theme, &answers)
		answers.DBPath = dbPath
		answers.DBConn = dbConn

		fmt.Fprintf(out, "%sSupport contact:%s short note for users who need help.%s\n", theme.AccentIfEnabled(), theme.ResetIfEnabled(), theme.ResetIfEnabled())
		answers.SupportEmail = promptWithDefault(reader, out, theme, "Support e-mail", answers.SupportEmail)

		fmt.Fprintf(out, "%sRealtime:%s toggle Safecast live devices.%s\n", theme.AccentIfEnabled(), theme.ResetIfEnabled(), theme.ResetIfEnabled())
		answers.SafecastLive = promptYesNo(reader, out, theme, "Enable Safecast realtime", answers.SafecastLive)

		suggestedArchive := suggestArchivePath(answers.ArchivePath, answers.Port, answers.DataPath)
		fmt.Fprintf(out, "%sArchives:%s JSON dumps live under a port-specific folder.%s\n", theme.AccentIfEnabled(), theme.ResetIfEnabled(), theme.ResetIfEnabled())
		answers.ArchivePath = promptWithDefault(reader, out, theme, "Archive dir", suggestedArchive)

		fmt.Fprintf(out, "%sImport data:%s optional first sync before the service starts.%s\n", theme.AccentIfEnabled(), theme.ResetIfEnabled(), theme.ResetIfEnabled())
		answers.ImportEnable = promptYesNo(reader, out, theme, "Fetch initial .tgz", answers.ImportEnable)
		if answers.ImportEnable {
			answers.ImportTGZURL = promptWithDefault(reader, out, theme, "Import .tgz URL", defaultOr(answers.ImportTGZURL, "https://pelora.org/api/json/weekly.tgz"))
		} else {
			answers.ImportTGZURL = ""
		}

		port := answers.Port
		for {
			fmt.Fprintf(out, "\n%sReview:%s\n", theme.AccentIfEnabled(), theme.ResetIfEnabled())
			fmt.Fprintf(out, "  [1] HTTPS:   %s\n", formatHTTPSChoice(answers.NeedCert, answers.Domain))
			fmt.Fprintf(out, "  [2] Port:    %d\n", port)
			fmt.Fprintf(out, "  [3] DB:      %s", answers.DBType)
			if answers.DBPath != "" {
				fmt.Fprintf(out, " (%s)", answers.DBPath)
			}
			fmt.Fprintln(out)
			fmt.Fprintf(out, "  [4] Support: %s\n", displayValue(answers.SupportEmail))
			fmt.Fprintf(out, "  [5] Live:    %t\n", answers.SafecastLive)
			fmt.Fprintf(out, "  [6] Archive: %s\n", displayValue(answers.ArchivePath))
			fmt.Fprintf(out, "  [7] Import:  %s\n", formatImportChoice(answers.ImportEnable, answers.ImportTGZURL))
			if reader.err != nil {
				return fmt.Errorf("read setup answers: %w", reader.err)
			}
			fmt.Fprintf(out, "      Service: %s\n", serviceName(port))

			action := promptWithDefault(reader, out, theme, "apply / edit number / restart / quit", "quit")
			if reader.err != nil {
				return fmt.Errorf("read setup confirmation: %w", reader.err)
			}
			action = strings.ToLower(strings.TrimSpace(action))

			if action == "apply" {
				break
			}
			if action == "restart" {
				fmt.Fprintf(out, "%sRestarting with current answers as defaults.%s\n\n", theme.PromptIfEnabled(), theme.ResetIfEnabled())
				continue outer
			}
			if action == "quit" {
				return errors.New("setup wizard cancelled by user")
			}

			previousPort := port
			switch action {
			case "1":
				answers.NeedCert = promptYesNo(reader, out, theme, "Issue HTTPS certificate", answers.NeedCert)
				if answers.NeedCert {
					fmt.Fprintf(out, "%s80 and 443 stay reserved for HTTPS.%s\n", theme.AccentIfEnabled(), theme.ResetIfEnabled())
					answers.Domain = promptWithDefault(reader, out, theme, "Domain", defaultOr(answers.Domain, ""))
					answers.Port = 443
				} else {
					answers.Domain = ""
					answers.Port = promptPort(reader, out, theme, choosePortLabel(false), suggestPort(false, answers.Port))
				}
				port = answers.Port
			case "2":
				if answers.NeedCert {
					fmt.Fprintf(out, "%sHTTPS keeps port at 443 for clarity.%s\n", theme.PromptIfEnabled(), theme.ResetIfEnabled())
					answers.Port = 443
				} else {
					answers.Port = promptPort(reader, out, theme, choosePortLabel(false), answers.Port)
				}
				port = answers.Port
			case "3":
				options = availableDBTypes()
				answers.DBType = promptChoice(reader, out, theme, "Database engine", options, pickDefault(options, answers.DBType))
				answers.DBPath, answers.DBConn = promptDatabaseConfig(reader, out, theme, &answers)
			case "4":
				answers.SupportEmail = promptWithDefault(reader, out, theme, "Support e-mail", answers.SupportEmail)
			case "5":
				answers.SafecastLive = promptYesNo(reader, out, theme, "Enable Safecast realtime", answers.SafecastLive)
			case "6":
				suggestedArchive = suggestArchivePath(answers.ArchivePath, answers.Port, answers.DataPath)
				answers.ArchivePath = promptWithDefault(reader, out, theme, "JSON archive directory", suggestedArchive)
			case "7":
				answers.ImportEnable = promptYesNo(reader, out, theme, "Fetch initial import .tgz", answers.ImportEnable)
				if answers.ImportEnable {
					answers.ImportTGZURL = promptWithDefault(reader, out, theme, "Import .tgz URL", defaultOr(answers.ImportTGZURL, "https://pelora.org/api/json/weekly.tgz"))
				} else {
					answers.ImportTGZURL = ""
				}
			}
			if port != previousPort {
				if answers.DBPath == suggestFileDBPath(answers.DBType, previousPort, "") {
					answers.DBPath = suggestFileDBPath(answers.DBType, port, "")
				}
				if answers.ArchivePath == suggestArchivePath("", previousPort) {
					answers.ArchivePath = suggestArchivePath("", port)
				}
			}
		}

		paths, err := resolveServicePaths(answers.Port)
		if err != nil {
			return err
		}
		if err := installService(platform, paths, answers); err != nil {
			return err
		}
		fmt.Fprintf(out, "\n%sService started.%s\nProgram: %s\nLog: %s\n", theme.SuccessIfEnabled(), theme.ResetIfEnabled(), paths.binary, paths.log)
		printUsageHint(out, theme, answers.Domain, answers.Port)
		return nil
	}
}

func existingDefaults(defaults Defaults) (Defaults, error) {
	port := defaults.Port
	if defaults.Domain != "" {
		port = 443
	}
	paths, err := resolveServicePaths(port)
	if err != nil {
		return Defaults{}, err
	}
	stored, err := readServiceDefaults(paths)
	if errors.Is(err, os.ErrNotExist) {
		return defaults, nil
	}
	if err != nil {
		return Defaults{}, fmt.Errorf("read existing service settings: %w", err)
	}
	defaults.Domain = defaultOr(defaults.Domain, stored.Domain)
	if defaults.DBType == "" || defaults.DBType == stored.DBType {
		defaults.DBType = stored.DBType
		defaults.DBPath = defaultOr(defaults.DBPath, stored.DBPath)
		defaults.DBConn = defaultOr(defaults.DBConn, stored.DBConn)
	}
	defaults.SupportEmail = defaultOr(defaults.SupportEmail, stored.SupportEmail)
	defaults.ArchivePath = defaultOr(defaults.ArchivePath, stored.ArchivePath)
	defaults.DataPath = defaultOr(defaults.DataPath, stored.DataPath)
	defaults.DEMPath = defaultOr(defaults.DEMPath, stored.DEMPath)
	defaults.SafecastLive = defaults.SafecastLive || stored.SafecastLive
	if !defaults.DEMSet {
		defaults.DEM = stored.DEM
	}
	if defaults.DEM == "" {
		defaults.DEM = "srtm90"
	}
	return defaults, nil
}

func availableDBTypes() []string {
	return []string{"sqlite", "chai", "pgx", "clickhouse"}
}

// enrichDefaults derives per-field defaults so restarts can reuse the latest
// answers. When a PostgreSQL connection string is present, we parse it into the
// individual prompts to keep the experience consistent with Go's preference for
// explicit state.
func enrichDefaults(defaults Defaults) Defaults {
	if strings.TrimSpace(defaults.Domain) != "" {
		defaults.NeedCert = true
	}
	if strings.TrimSpace(defaults.ImportTGZURL) != "" {
		defaults.ImportEnable = true
	}
	if defaults.DBType != "pgx" || strings.TrimSpace(defaults.DBConn) == "" {
		return defaults
	}
	parsed, err := url.Parse(defaults.DBConn)
	if err != nil {
		return defaults
	}
	if defaults.PGHost == "" {
		defaults.PGHost = parsed.Hostname()
	}
	if defaults.PGPort == "" {
		defaults.PGPort = parsed.Port()
	}
	if parsed.User != nil {
		if defaults.PGUser == "" {
			defaults.PGUser = parsed.User.Username()
		}
		if defaults.PGPassword == "" {
			if pw, ok := parsed.User.Password(); ok {
				defaults.PGPassword = pw
			}
		}
	}
	if defaults.PGDatabase == "" {
		defaults.PGDatabase = strings.TrimPrefix(parsed.Path, "/")
	}
	return defaults
}

// pickDefault ensures the chosen default is visible in the options list. If an
// old value no longer applies, the wizard falls back to the first item so the
// prompt remains consistent.
func pickDefault(options []string, def string) string {
	for _, opt := range options {
		if strings.EqualFold(opt, def) {
			return opt
		}
	}
	return options[0]
}

// choosePortLabel keeps the wording short while hinting at the best practice
// for TLS setups. The split keeps the prompts tidy and close to the decision
// about certificates.
func choosePortLabel(needCert bool) string {
	if needCert {
		return "HTTPS port (443 recommended)"
	}
	return "HTTP port (e.g. 8765)"
}

// suggestPort proposes a sensible port based on whether TLS is requested. When
// switching to HTTPS we lean toward 443 unless the operator already chose
// something explicit.
func suggestPort(needCert bool, current int) int {
	if needCert && (current == 0 || current == 8765) {
		return 443
	}
	if current > 0 {
		return current
	}
	return 8765
}

// promptPort asks for the listening port and retries on invalid input so the
// wizard never aborts due to a typo. The select-based reader keeps the flow
// cancellable without locks.
func promptPort(reader *wizardInput, out io.Writer, theme colorTheme, label string, current int) int {
	for {
		portStr := promptWithDefault(reader, out, theme, label, strconv.Itoa(current))
		port, err := strconv.Atoi(portStr)
		if reader.err != nil {
			return current
		}
		if err == nil && port > 0 && port <= 65535 {
			return port
		}
		fmt.Fprintf(out, "%sEnter a port from 1 through 65535.%s\n", theme.PromptIfEnabled(), theme.ResetIfEnabled())
	}
}

// promptDigits keeps numeric string fields (like PostgreSQL port) constrained to digits only.
// Using a loop instead of panicking mirrors the Go proverb about solid, direct code.
func promptDigits(reader *wizardInput, out io.Writer, theme colorTheme, label, current string) string {
	cleaned := strings.TrimSpace(current)
	if cleaned == "" {
		cleaned = "0"
	}
	for {
		answer := promptWithDefault(reader, out, theme, label, cleaned)
		if reader.err != nil {
			return cleaned
		}
		if digits, err := strconv.Atoi(answer); err == nil && digits > 0 && digits <= 65535 {
			return answer
		}
		fmt.Fprintf(out, "%sDigits only, please.%s\n", theme.PromptIfEnabled(), theme.ResetIfEnabled())
	}
}

// promptDatabaseConfig prints detailed hints for the selected database and
// returns the appropriate path or connection string. File databases get a
// suggested /var/lib directory that includes the port for clarity, while
// network databases receive structured prompts. Channel-based prompts keep the
// flow cancellable.
func promptDatabaseConfig(reader *wizardInput, out io.Writer, theme colorTheme, answers *Defaults) (string, string) {
	if answers.DBType == "pgx" {
		fmt.Fprintf(out, "%sPostgreSQL (pgx driver):%s defaults assume a local server with an empty password. Adjust to match your cluster.%s\n", theme.AccentIfEnabled(), theme.ResetIfEnabled(), theme.ResetIfEnabled())
		host := promptWithDefault(reader, out, theme, "Host", defaultOr(answers.PGHost, "localhost"))
		port := promptDigits(reader, out, theme, "Port", defaultOr(answers.PGPort, "5432"))
		user := promptWithDefault(reader, out, theme, "User", defaultOr(answers.PGUser, "postgres"))
		password := answers.PGPassword
		fmt.Fprint(out, "Password (Enter to keep current): ")
		if entered, err := reader.line(); err == nil && entered != "" {
			password = entered
		}
		dbname := promptWithDefault(reader, out, theme, "Database name", defaultOr(answers.PGDatabase, "chicha"))
		answers.PGHost, answers.PGPort, answers.PGUser, answers.PGPassword, answers.PGDatabase = host, port, user, password, dbname
		return "", buildPostgresURI(answers.DBConn, host, port, user, password, dbname)
	}

	if answers.DBType == "clickhouse" {
		fmt.Fprint(out, "ClickHouse connection URI (Enter to keep current): ")
		connection, _ := reader.line()
		return "", defaultOr(strings.TrimSpace(connection), answers.DBConn)
	}

	defaultPath := suggestFileDBPath(answers.DBType, answers.Port, answers.DBPath, answers.DataPath)
	fmt.Fprintf(out, "%sFile database:%s the wizard will create directories if missing. Suggested path keeps port in the folder for clarity.%s\n", theme.AccentIfEnabled(), theme.ResetIfEnabled(), theme.ResetIfEnabled())
	return promptWithDefault(reader, out, theme, "Database file path", defaultPath), ""
}

// buildPostgresURI assembles a connection string while omitting the colon when
// the password is empty. Keeping the string builder here avoids surprises in
// the calling flow.
func buildPostgresURI(previousURI, host, port, user, password, dbname string) string {
	credentials := url.User(user)
	if password != "" {
		credentials = url.UserPassword(user, password)
	}
	connection := url.URL{Scheme: "postgres", User: credentials, Host: net.JoinHostPort(host, port), Path: "/" + dbname}
	if previous, err := url.Parse(previousURI); err == nil && (previous.Scheme == "postgres" || previous.Scheme == "postgresql") {
		connection.RawQuery = previous.RawQuery
	}
	return connection.String()
}

func suggestFileDBPath(dbType string, port int, existing string, dataPaths ...string) string {
	if existing != "" {
		return existing
	}
	paths, err := resolveServicePaths(port)
	if err != nil {
		return ""
	}
	if len(dataPaths) > 0 {
		paths = paths.withDataPath(dataPaths[0])
	}
	return filepath.Join(paths.data, "database."+dbType)
}

func suggestArchivePath(existing string, port int, dataPaths ...string) string {
	if existing != "" {
		return existing
	}
	paths, err := resolveServicePaths(port)
	if err != nil {
		return ""
	}
	if len(dataPaths) > 0 {
		paths = paths.withDataPath(dataPaths[0])
	}
	return filepath.Join(paths.data, "archives")
}

// prepareDBPath creates the directory tree for file databases so systemd never
// fails on startup due to missing folders. Network databases skip this step.
func prepareDBPath(dbType, dbPath string) error {
	if dbType == "pgx" || dbType == "clickhouse" || strings.TrimSpace(dbPath) == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o750); err != nil {
		return fmt.Errorf("create db directory: %w", err)
	}
	return nil
}

// prepareArchivePath ensures the archive destination exists before the service
// starts so scheduled exports never fail on missing directories.
func prepareArchivePath(path string) error {
	cleaned := strings.TrimSpace(path)
	if cleaned == "" {
		return nil
	}
	if err := os.MkdirAll(cleaned, 0o750); err != nil {
		return fmt.Errorf("create archive directory: %w", err)
	}
	return nil
}

// displayValue converts empty strings into a human-friendly placeholder for the
// review line, keeping the summary readable even when defaults are blank.
func displayValue(v string) string {
	if strings.TrimSpace(v) == "" {
		return "(empty)"
	}
	return v
}

// formatHTTPSChoice keeps the review summary compact while showing whether a
// certificate will be requested and which domain will be used.
func formatHTTPSChoice(needCert bool, domain string) string {
	if !needCert {
		return "no (HTTP only)"
	}
	return fmt.Sprintf("yes (%s, ports 80+443)", displayValue(domain))
}

// formatImportChoice keeps the review summary compact and explicit about
// whether the operator asked for an initial import and from where.
func formatImportChoice(enabled bool, url string) string {
	if !enabled {
		return "skip"
	}
	return displayValue(url)
}

// defaultOr falls back when the candidate string is empty. This keeps prompt
// defaults meaningful even when previous values were blank.
func defaultOr(candidate, fallback string) string {
	if strings.TrimSpace(candidate) != "" {
		return candidate
	}
	return fallback
}

// promptWithDefault displays the current choice so an empty line keeps it.
func promptWithDefault(reader *wizardInput, out io.Writer, theme colorTheme, label, def string) string {
	fmt.Fprintf(out, "%s❯ %s%s [%s]: %s", theme.PromptIfEnabled(), label, theme.ResetIfEnabled(), def, theme.ResetIfEnabled())
	line, err := reader.line()
	if err != nil {
		return def
	}
	trimmed := strings.TrimSpace(line)
	if trimmed == "" {
		return def
	}
	return trimmed
}

// promptChoice highlights the default among the available settings.
func promptChoice(reader *wizardInput, out io.Writer, theme colorTheme, label string, options []string, def string) string {
	fmt.Fprintf(out, "%s❯ %s%s\n", theme.PromptIfEnabled(), label, theme.ResetIfEnabled())
	defaultIndex := 0
	for i, opt := range options {
		if strings.EqualFold(opt, def) {
			defaultIndex = i
			break
		}
	}
	for i, opt := range options {
		marker := " "
		if i == defaultIndex {
			marker = "*"
		}
		fmt.Fprintf(out, "  [%d] %s %s\n", i+1, marker, opt)
	}
	fmt.Fprintf(out, "%sSelect option [%d]: %s", theme.PromptIfEnabled(), defaultIndex+1, theme.ResetIfEnabled())
	line, err := reader.line()
	if err != nil {
		return options[defaultIndex]
	}
	trimmed := strings.TrimSpace(line)
	if trimmed == "" {
		return options[defaultIndex]
	}
	idx, err := strconv.Atoi(trimmed)
	if err != nil || idx < 1 || idx > len(options) {
		return options[defaultIndex]
	}
	return options[idx-1]
}

// promptYesNo keeps boolean prompts consistent by mapping to a short yes/no
// chooser. Returning a bool avoids string parsing downstream and keeps the
// control flow obvious for future maintainers.
func promptYesNo(reader *wizardInput, out io.Writer, theme colorTheme, label string, current bool) bool {
	options := []string{"no", "yes"}
	def := 1
	if !current {
		def = 0
	}
	choice := promptChoice(reader, out, theme, label, options, options[def])
	return strings.EqualFold(choice, "yes")
}

// wizardInput keeps a single reader for the interactive command. If the
// input disappears, the review step refuses to apply partial answers.
type wizardInput struct {
	*bufio.Scanner
	err error
}

func (in *wizardInput) line() (string, error) {
	if in.err != nil {
		return "", in.err
	}
	if in.Scan() {
		return in.Text(), nil
	}
	in.err = in.Scanner.Err()
	if in.err == nil {
		in.err = io.EOF
	}
	return "", in.err
}

func buildExecArgs(port int, domain, dbType, dbPath, dbConn, support string, safecast bool, archiveDir string, importEnabled bool, importURL string) []string {
	args := []string{"-desktop=false", "-db-type", dbType}
	if strings.TrimSpace(domain) != "" {
		args = append(args, "-domain", domain, "-port", strconv.Itoa(port))
	} else {
		args = append(args, "-port", strconv.Itoa(port))
	}
	if dbType == "pgx" || dbType == "clickhouse" {
		if strings.TrimSpace(dbConn) != "" {
			args = append(args, "-db-conn", dbConn)
		}
	} else if strings.TrimSpace(dbPath) != "" {
		args = append(args, "-db-path", dbPath)
	}
	if strings.TrimSpace(support) != "" {
		args = append(args, "-support-email", support)
	}
	if safecast {
		args = append(args, "-safecast-realtime")
	}
	if strings.TrimSpace(archiveDir) != "" {
		args = append(args, "-json-archive-path", archiveDir)
	}
	if importEnabled && strings.TrimSpace(importURL) != "" {
		args = append(args, "-import-tgz-url", importURL)
	}
	return args
}

func quoteSystemdArgument(argument string) (string, error) {
	if strings.ContainsAny(argument, "\x00\r\n") {
		return "", errors.New("systemd argument contains control characters")
	}
	escaped := strings.ReplaceAll(argument, `\`, `\\`)
	escaped = strings.ReplaceAll(escaped, `"`, `\"`)
	escaped = strings.ReplaceAll(escaped, `%`, `%%`)
	return `"` + escaped + `"`, nil
}

func printUsageHint(out io.Writer, theme colorTheme, domain string, port int) {
	target := fmt.Sprintf("http://localhost:%d", port)
	note := ""
	if trimmed := strings.TrimSpace(domain); trimmed != "" {
		target = fmt.Sprintf("https://%s", trimmed)
		note = "TLS uses ports 80/443 automatically; leave them open for Let's Encrypt."
	}
	fmt.Fprintf(out, "\n%sUse:%s open %s in your browser. %s\n", theme.AccentIfEnabled(), theme.ResetIfEnabled(), target, note)
}

func quoteShellArgument(argument string) (string, error) {
	if strings.ContainsAny(argument, "\x00\r\n") {
		return "", errors.New("shell argument contains control characters")
	}
	return "'" + strings.ReplaceAll(argument, "'", "'\\''") + "'", nil
}

func (c colorTheme) AccentIfEnabled() string {
	if c.Enabled {
		return c.Accent
	}
	return ""
}

// PromptIfEnabled mirrors AccentIfEnabled for prompt highlights.
func (c colorTheme) PromptIfEnabled() string {
	if c.Enabled {
		return c.Prompt
	}
	return ""
}

// SuccessIfEnabled highlights confirmations without forcing colour-only output.
func (c colorTheme) SuccessIfEnabled() string {
	if c.Enabled {
		return c.Success
	}
	return ""
}

// ResetIfEnabled returns the reset sequence only when colours were used.
func (c colorTheme) ResetIfEnabled() string {
	if c.Enabled {
		return c.Reset
	}
	return ""
}
