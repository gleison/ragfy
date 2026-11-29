package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"ragfy/internal/api"
	"ragfy/internal/buildinfo"
	appconfig "ragfy/internal/config"
	"ragfy/internal/digest"
	"ragfy/internal/extraction"
	"ragfy/internal/hook"
	"ragfy/internal/knowledge"
	"ragfy/internal/model"
	"ragfy/internal/platform"
	"ragfy/internal/reconciliation"
	"ragfy/internal/retrieval"
	"ragfy/internal/service"
	"ragfy/internal/settings"
	setupflow "ragfy/internal/setup"
	statusview "ragfy/internal/status"
	"ragfy/internal/storage/sqlite"
	"ragfy/internal/updater"
)

var errUnknownCommand = errors.New("unknown command")

func main() {
	if len(os.Args) > 1 && os.Args[1] == "hook" {
		action := ""
		source := ""
		if len(os.Args) > 2 {
			action = os.Args[2]
		}
		if len(os.Args) > 3 {
			source = os.Args[3]
		}
		dataDirectory, _ := platform.AppDataDir()
		hook.Run(action, source, dataDirectory, settings.ListenAddress, os.Stdin, os.Stdout)
		return
	}
	command := "status"
	if len(os.Args) > 1 {
		command = os.Args[1]
	}
	if err := run(command, os.Args); err != nil {
		if errors.Is(err, errUnknownCommand) {
			os.Exit(2)
		}
		fmt.Fprintln(os.Stderr, "ragfy:", err)
		os.Exit(1)
	}
}

func run(command string, arguments []string) error {
	if requestedCommandHelp(commandArguments(arguments)) && writeCommandHelp(os.Stdout, command) {
		return nil
	}
	switch command {
	case "serve":
		return serve()
	case "install":
		return install()
	case "uninstall":
		return uninstallCommand(commandArguments(arguments), os.Stdout)
	case "status":
		return statusCommand(commandArguments(arguments), os.Stdout)
	case "setup":
		return setupCommand(commandArguments(arguments), os.Stdout)
	case "ingest":
		if err := requireSetup(); err != nil {
			return err
		}
		return ingest(commandArguments(arguments), os.Stdout)
	case "search":
		if err := requireSetup(); err != nil {
			return err
		}
		return search(commandArguments(arguments), os.Stdout)
	case "sessions":
		if err := requireSetup(); err != nil {
			return err
		}
		return sessionsCommand(commandArguments(arguments), os.Stdout)
	case "recalls":
		if err := requireSetup(); err != nil {
			return err
		}
		return recallsCommand(commandArguments(arguments), os.Stdout)
	case "version", "--version":
		fmt.Fprintf(os.Stdout, "ragfy %s (%s, %s)\n", buildinfo.DisplayVersion(), buildinfo.Commit, buildinfo.Date)
		return nil
	case "update":
		return updater.Run(os.Stdin, os.Stdout, os.Stderr)
	case "help", "-h", "--help":
		return helpCommand(commandArguments(arguments), os.Stdout)
	default:
		writeGlobalHelp(os.Stdout)
		return fmt.Errorf("%w: %s", errUnknownCommand, command)
	}
}

func setupCommand(arguments []string, output io.Writer) error {
	if len(arguments) > 0 && arguments[0] == "hooks" {
		if len(arguments) == 2 && (arguments[1] == "--help" || arguments[1] == "-h") {
			writeCommandHelp(output, "setup hooks")
			return nil
		}
		if len(arguments) != 1 {
			return errors.New("usage: ragfy setup hooks")
		}
		return setupHooks()
	}
	if len(arguments) != 0 {
		return errors.New("usage: ragfy setup [hooks]")
	}
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	return setupflow.Run(context.Background(), executable, os.Stdin, output)
}

func requestedCommandHelp(arguments []string) bool {
	return len(arguments) == 1 && (arguments[0] == "--help" || arguments[0] == "-h")
}

func commandArguments(arguments []string) []string {
	if len(arguments) <= 2 {
		return nil
	}
	return arguments[2:]
}

func statusCommand(arguments []string, output io.Writer) error {
	flags := flag.NewFlagSet("status", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	asJSON := flags.Bool("json", false, "write machine-readable status")
	verbose := flags.Bool("verbose", false, "show diagnostic paths and errors")
	if err := flags.Parse(arguments); err != nil || flags.NArg() != 0 {
		return errors.New("usage: ragfy status [--json|--verbose]")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	report := statusview.Inspect(ctx, buildinfo.DisplayVersion(), settings.ListenAddress)
	return statusview.Write(output, report, *asJSON, *verbose)
}

func ingest(arguments []string, output io.Writer) error {
	flags := flag.NewFlagSet("ingest", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	project := flags.String("project", "", "limit extracted knowledge to a project")
	text := flags.String("text", "", "process text directly instead of files")
	title := flags.String("title", "", "title for manually ingested text")
	provider := flags.String("provider", "", "use codex or claude for knowledge extraction")
	if err := flags.Parse(arguments); err != nil {
		return errors.New("run `ragfy help ingest` for usage")
	}
	payload := api.IngestPayload{Project: *project, Text: *text, Title: *title, Provider: *provider}
	if *provider != "" && *provider != "codex" && *provider != "claude" {
		return errors.New("provider must be codex or claude")
	}
	if strings.TrimSpace(*text) != "" {
		if flags.NArg() != 0 {
			return errors.New("text ingest does not accept a path; run `ragfy help ingest`")
		}
	} else {
		if flags.NArg() != 1 || strings.TrimSpace(*title) != "" {
			return errors.New("provide one path or use --text; run `ragfy help ingest`")
		}
		absolutePath, err := resolveIngestPath(flags.Arg(0))
		if err != nil {
			return fmt.Errorf("resolve ingest path: %w", err)
		}
		payload.Path = absolutePath
	}
	return platform.RequestIngest(payload, settings.ListenAddress, output)
}

func resolveIngestPath(path string) (string, error) {
	return filepath.Abs(path)
}

func search(arguments []string, output io.Writer) error {
	flags := flag.NewFlagSet("search", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	project := flags.String("project", "", "include memories scoped to a project")
	if err := flags.Parse(arguments); err != nil || flags.NArg() == 0 {
		return errors.New("provide a search phrase; run `ragfy help search`")
	}
	return platform.RequestSearch(strings.Join(flags.Args(), " "), *project, settings.ListenAddress, output)
}

func sessionsCommand(arguments []string, output io.Writer) error {
	if len(arguments) == 0 {
		return errors.New("usage: ragfy sessions list|show|forget")
	}
	action := arguments[0]
	remaining, asJSON, err := jsonCommandArguments(arguments[1:])
	if err != nil {
		return errors.New("run `ragfy help sessions` for usage")
	}
	sessionID := ""
	switch action {
	case "list":
		if len(remaining) != 0 {
			return errors.New("usage: ragfy sessions list [--json]")
		}
	case "show", "forget":
		if len(remaining) != 1 {
			return fmt.Errorf("usage: ragfy sessions %s <session-id> [--json]", action)
		}
		sessionID = remaining[0]
	default:
		return fmt.Errorf("unknown sessions action %q", action)
	}
	body, err := platform.RequestSessions(action, sessionID, settings.ListenAddress)
	if err != nil {
		return err
	}
	if asJSON {
		fmt.Fprintln(output, string(body))
		return nil
	}
	switch action {
	case "list":
		var sessions []knowledge.Session
		if err := json.Unmarshal(body, &sessions); err != nil {
			return err
		}
		if len(sessions) == 0 {
			fmt.Fprintln(output, "No digested sessions found.")
			return nil
		}
		for _, session := range sessions {
			fmt.Fprintf(output, "%s  %s  provider=%s project=%s sources=%d active=%d superseded=%d\n", session.ID, session.DigestedAt, valueOrDash(session.Provider), valueOrDash(session.Project), session.SourceVersions, session.ActiveRecords, session.SupersededRecords)
		}
	case "show":
		var session knowledge.Session
		if err := json.Unmarshal(body, &session); err != nil {
			return err
		}
		writeSession(output, session)
	case "forget":
		var result knowledge.ForgetResult
		if err := json.Unmarshal(body, &result); err != nil {
			return err
		}
		fmt.Fprintf(output, "Forgot session %s: removed %d source versions, %d records, and %d recall events; reactivated %d records.\n", result.SessionID, result.RemovedSources, result.RemovedRecords, result.RemovedRecalls, result.ReactivatedRecords)
	}
	return nil
}

func writeSession(output io.Writer, session knowledge.Session) {
	fmt.Fprintf(output, "Session %s\nProvider: %s\nProject: %s\nDigested: %s\nTranscript hash: %s\nSource versions: %d\nRecords: %d active, %d superseded\n", session.ID, valueOrDash(session.Provider), valueOrDash(session.Project), session.DigestedAt, session.TranscriptHash, session.SourceVersions, session.ActiveRecords, session.SupersededRecords)
	for _, source := range session.Sources {
		fmt.Fprintf(output, "\nSource %s\n  Created: %s\n  Provider: %s\n  Project: %s\n  Hash: %s\n", source.ID, source.CreatedAt, valueOrDash(source.Provider), valueOrDash(source.Project), source.ContentHash)
	}
	for _, document := range session.Documents {
		fmt.Fprintf(output, "\n[%s] %s (%s, %s)\n%s\n", document.Status, document.Title, document.Kind, document.SourceID, document.Content)
		if document.SupersededBy != "" {
			fmt.Fprintf(output, "Superseded by: %s (%s)\n", document.SupersededBy, document.ConsolidationReason)
		}
	}
}

func recallsCommand(arguments []string, output io.Writer) error {
	if len(arguments) == 0 {
		return errors.New("usage: ragfy recalls list|show|explain|feedback")
	}
	action := arguments[0]
	remaining, asJSON, err := jsonCommandArguments(arguments[1:])
	if err != nil {
		return errors.New("run `ragfy help recalls` for usage")
	}
	recallID, feedback := "", ""
	rank := 0
	switch action {
	case "list":
		if len(remaining) != 0 {
			return errors.New("usage: ragfy recalls list [--json]")
		}
	case "show", "explain":
		if len(remaining) != 1 {
			return fmt.Errorf("usage: ragfy recalls %s <recall-id> [--json]", action)
		}
		recallID = remaining[0]
	case "feedback":
		if len(remaining) != 3 {
			return errors.New("usage: ragfy recalls feedback <recall-id> <candidate-rank> useful|irrelevant [--json]")
		}
		recallID = remaining[0]
		rank, err = strconv.Atoi(remaining[1])
		feedback = remaining[2]
		if err != nil || rank <= 0 || feedback != "useful" && feedback != "irrelevant" {
			return errors.New("candidate rank must be positive and feedback must be useful or irrelevant")
		}
	default:
		return fmt.Errorf("unknown recalls action %q", action)
	}
	var body []byte
	if action == "feedback" {
		body, err = platform.RequestRecallFeedback(recallID, rank, feedback, settings.ListenAddress)
	} else {
		body, err = platform.RequestRecalls(recallID, settings.ListenAddress)
	}
	if err != nil {
		return err
	}
	if asJSON {
		fmt.Fprintln(output, string(body))
		return nil
	}
	if action == "list" {
		var events []knowledge.RecallEvent
		if err := json.Unmarshal(body, &events); err != nil {
			return err
		}
		if len(events) == 0 {
			fmt.Fprintln(output, "No recalled prompts recorded.")
			return nil
		}
		for _, event := range events {
			fmt.Fprintf(output, "%s  %s  session=%s selected=%d candidates=%d  %s\n", event.ID, event.CreatedAt, event.SessionID, event.ResultCount, event.CandidateCount, truncateLine(event.Prompt, 80))
		}
		return nil
	}
	if action == "feedback" {
		var result knowledge.RecallResult
		if err := json.Unmarshal(body, &result); err != nil {
			return err
		}
		fmt.Fprintf(output, "Marked candidate %d from recall %s as %s.\n", result.Rank, recallID, result.Feedback)
		return nil
	}
	var event knowledge.RecallEvent
	if err := json.Unmarshal(body, &event); err != nil {
		return err
	}
	if action == "explain" {
		writeRecallExplanation(output, event)
	} else {
		writeRecallShow(output, event)
	}
	return nil
}

func writeRecallHeader(output io.Writer, event knowledge.RecallEvent) {
	fmt.Fprintf(output, "Recall %s\nSession: %s\nSource: %s\nProject: %s\nCreated: %s\nPrompt: %s\n", event.ID, event.SessionID, event.Source, valueOrDash(event.Project), event.CreatedAt, event.Prompt)
}

func writeRecallShow(output io.Writer, event knowledge.RecallEvent) {
	writeRecallHeader(output, event)
	if event.ResultCount == 0 {
		fmt.Fprintln(output, "\nNo memories were injected.")
		return
	}
	fmt.Fprintln(output, "\nInjected memories:")
	for _, result := range event.Results {
		if result.Status != "selected" {
			continue
		}
		feedback := result.Feedback
		if feedback == "" {
			feedback = "unrated"
		}
		fmt.Fprintf(output, "\n[candidate %d, injected %d] %s\nfeedback=%s\n%s\n", result.Rank, result.SelectedRank, result.Title, feedback, result.Content)
	}
}

func writeRecallExplanation(output io.Writer, event knowledge.RecallEvent) {
	writeRecallHeader(output, event)
	fmt.Fprintf(output, "Candidates: %d; selected: %d; score cutoff: %.4f; lexical-match score cutoff: %.4f\n", event.CandidateCount, event.ResultCount, event.ScoreCutoff, event.LexicalCutoff)
	for _, result := range event.Results {
		status := result.Status
		if result.SelectedRank > 0 {
			status += fmt.Sprintf(" selected_rank=%d", result.SelectedRank)
		}
		if result.Feedback != "" {
			status += " feedback=" + result.Feedback
		}
		fmt.Fprintf(output, "\n[%d] %s (%s, %s)\nstatus=%s score=%.4f semantic=%.4f lexical=%.4f project_boost=%.2f\n%s\n", result.Rank, result.Title, result.Kind, result.SourceID, status, result.Score, result.SemanticScore, result.LexicalScore, result.ProjectBoost, result.Content)
	}
}

func jsonCommandArguments(arguments []string) ([]string, bool, error) {
	remaining := make([]string, 0, len(arguments))
	asJSON := false
	for _, argument := range arguments {
		if argument == "--json" {
			if asJSON {
				return nil, false, errors.New("duplicate --json")
			}
			asJSON = true
			continue
		}
		if strings.HasPrefix(argument, "-") {
			return nil, false, fmt.Errorf("unknown option %s", argument)
		}
		remaining = append(remaining, argument)
	}
	return remaining, asJSON, nil
}

func valueOrDash(value string) string {
	if strings.TrimSpace(value) == "" {
		return "-"
	}
	return value
}

func truncateLine(value string, limit int) string {
	value = strings.Join(strings.Fields(value), " ")
	if len(value) <= limit {
		return value
	}
	return value[:limit-3] + "..."
}

func serve() (resultErr error) {
	dataDirectory, err := prepareDataDirectory()
	if err != nil {
		return err
	}
	logFile, err := openServiceLog(dataDirectory)
	if err != nil {
		return err
	}
	defer logFile.Close()
	log.SetOutput(logFile)
	defer func() {
		if resultErr != nil {
			log.Printf("startup failed: %v", resultErr)
		}
	}()
	configuration, err := appconfig.LoadRequired(filepath.Join(dataDirectory, "config.json"))
	if err != nil {
		return fmt.Errorf("load configuration: %w", err)
	}
	token, err := platform.LoadToken(filepath.Join(dataDirectory, "token"))
	if err != nil {
		return err
	}
	databasePath := filepath.Join(dataDirectory, "memory.sqlite")
	repository, err := sqlite.Open(sqlite.Config{Path: databasePath})
	if err != nil {
		return err
	}
	defer repository.Close()
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	log.Println("initializing local models; missing model files will be downloaded")
	embedder, err := model.NewLlamaWithConfig(ctx, filepath.Join(dataDirectory, "models"), configuration)
	if err != nil {
		log.Printf("startup failed: %v", err)
		return err
	}
	defer embedder.Close()
	log.Println("startup: validating embedding model and stored vectors")
	if err := service.RefreshEmbeddings(ctx, repository, embedder, configuration.Embedding.ModelVersion()); err != nil {
		log.Printf("startup failed: %v", err)
		return err
	}
	extractor, reconciler, err := knowledgePipeline(dataDirectory, configuration, embedder)
	if err != nil {
		return err
	}
	applicationService := service.New(service.Dependencies{
		Repository: repository,
		Embedder:   embedder,
		Extractor:  extractor,
		Retriever:  retrieval.NewHybrid(repository),
		Reconciler: reconciler,
		Runtime: service.RuntimeInfo{
			Version:        buildinfo.DisplayVersion(),
			Model:          configuration.Embedding.Name(),
			Pooling:        configuration.Embedding.Pooling,
			DatabasePath:   databasePath,
			ServiceLogPath: logFile.Name(),
		},
	})
	applicationService.StartWorker(ctx)
	server := &http.Server{Addr: settings.ListenAddress, Handler: applicationService.Routes(token), ReadHeaderTimeout: 3 * time.Second}
	go shutdownOnContext(ctx, server)
	listener, err := net.Listen("tcp", settings.ListenAddress)
	if err != nil {
		log.Printf("startup failed: %v", err)
		return err
	}
	log.Printf("startup: ready; %s active at http://%s", settings.ServiceName, settings.ListenAddress)
	err = server.Serve(listener)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func knowledgePipeline(dataDirectory string, configuration appconfig.Config, generator *model.Llama) (extraction.Extractor, reconciliation.Reconciler, error) {
	extractors := map[string]extraction.Extractor{}
	reconcilers := map[string]reconciliation.Reconciler{}
	if configuration.Generation != nil {
		verifier, err := generator.WithOutputGrammar(extraction.GroundingGrammar)
		if err != nil {
			return nil, nil, fmt.Errorf("compile grounding output grammar: %w", err)
		}
		reviewer, err := generator.WithOutputGrammar(extraction.ReviewGrammar)
		if err != nil {
			return nil, nil, fmt.Errorf("compile fact review output grammar: %w", err)
		}
		decisionReviewer, err := generator.WithOutputGrammar(extraction.DecisionRecoveryGrammar)
		if err != nil {
			return nil, nil, fmt.Errorf("compile decision recovery grammar: %w", err)
		}
		localExtractor := extraction.NewGenerative(generator, reviewer, verifier).WithDecisionRecovery(decisionReviewer)
		localReconciler := reconciliation.NewGenerative(generator)
		for _, source := range configuration.Integrations {
			extractors[source] = localExtractor
			reconcilers[source] = localReconciler
		}
		return extraction.NewRouter(extractors), reconciliation.NewRouter(reconcilers), nil
	}
	agentDirectory := filepath.Join(dataDirectory, "agent-exec")
	if err := os.MkdirAll(agentDirectory, 0700); err != nil {
		return nil, nil, err
	}
	schemaPath := filepath.Join(agentDirectory, "digest.schema.json")
	if err := os.WriteFile(schemaPath, []byte(digest.JSONSchema+"\n"), 0600); err != nil {
		return nil, nil, err
	}
	reviewSchemaPath := filepath.Join(agentDirectory, "fact-review.schema.json")
	if err := os.WriteFile(reviewSchemaPath, []byte(extraction.ReviewSchema+"\n"), 0600); err != nil {
		return nil, nil, err
	}
	groundingSchemaPath := filepath.Join(agentDirectory, "grounding.schema.json")
	if err := os.WriteFile(groundingSchemaPath, []byte(extraction.GroundingSchema+"\n"), 0600); err != nil {
		return nil, nil, err
	}
	decisionSchemaPath := filepath.Join(agentDirectory, "decision-recovery.schema.json")
	if err := os.WriteFile(decisionSchemaPath, []byte(extraction.DecisionRecoverySchema+"\n"), 0600); err != nil {
		return nil, nil, err
	}
	reconciliationSchemaPath := filepath.Join(agentDirectory, "reconciliation.schema.json")
	if err := os.WriteFile(reconciliationSchemaPath, []byte(reconciliation.JSONSchema+"\n"), 0600); err != nil {
		return nil, nil, err
	}
	if configuration.Enabled("codex") {
		codexExecutable, executableErr := findAgentExecutable("codex")
		if executableErr != nil {
			return nil, nil, executableErr
		}
		extractors["codex"] = extraction.NewGenerative(model.NewCodexGenerator(codexExecutable, agentDirectory, schemaPath), model.NewCodexGenerator(codexExecutable, agentDirectory, reviewSchemaPath), model.NewCodexGenerator(codexExecutable, agentDirectory, groundingSchemaPath)).WithDecisionRecovery(model.NewCodexGenerator(codexExecutable, agentDirectory, decisionSchemaPath))
		reconcilers["codex"] = reconciliation.NewGenerative(model.NewCodexGenerator(codexExecutable, agentDirectory, reconciliationSchemaPath))
	}
	if configuration.Enabled("claude") {
		claudeExecutable, executableErr := findAgentExecutable("claude")
		if executableErr != nil {
			return nil, nil, executableErr
		}
		extractors["claude"] = extraction.NewGenerative(model.NewClaudeGenerator(claudeExecutable, agentDirectory, digest.JSONSchema), model.NewClaudeGenerator(claudeExecutable, agentDirectory, extraction.ReviewSchema), model.NewClaudeGenerator(claudeExecutable, agentDirectory, extraction.GroundingSchema)).WithDecisionRecovery(model.NewClaudeGenerator(claudeExecutable, agentDirectory, extraction.DecisionRecoverySchema))
		reconcilers["claude"] = reconciliation.NewGenerative(model.NewClaudeGenerator(claudeExecutable, agentDirectory, reconciliation.JSONSchema))
	}
	return extraction.NewRouter(extractors), reconciliation.NewRouter(reconcilers), nil
}

func findAgentExecutable(name string) (string, error) {
	return platform.FindExecutable(name)
}

func prepareDataDirectory() (string, error) {
	dataDirectory, err := platform.AppDataDir()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dataDirectory, 0700); err != nil {
		return "", err
	}
	return dataDirectory, nil
}

func openServiceLog(dataDirectory string) (*os.File, error) {
	logDirectory := filepath.Join(dataDirectory, "logs")
	if err := os.MkdirAll(logDirectory, 0700); err != nil {
		return nil, err
	}
	return os.OpenFile(filepath.Join(logDirectory, "service.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
}

func shutdownOnContext(ctx context.Context, server *http.Server) {
	<-ctx.Done()
	shutdownContext, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = server.Shutdown(shutdownContext)
}

func install() error {
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	return platform.InstallService(executable)
}

func uninstallCommand(arguments []string, output io.Writer) error {
	flags := flag.NewFlagSet("uninstall", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	purge := flags.Bool("purge", false, "remove all Ragfy data")
	if err := flags.Parse(arguments); err != nil || flags.NArg() != 0 {
		return errors.New("usage: ragfy uninstall [--purge]")
	}
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	dataDirectory, err := platform.AppDataDir()
	if err != nil {
		return err
	}
	if err := setupflow.Uninstall(executable, *purge); err != nil {
		return err
	}
	if *purge {
		fmt.Fprintln(output, "Ragfy uninstalled and local data removed.")
	} else {
		fmt.Fprintf(output, "Ragfy uninstalled. Local data preserved at %s.\n", dataDirectory)
	}
	return nil
}

func setupHooks() error {
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	dataDirectory, err := platform.AppDataDir()
	if err != nil {
		return err
	}
	configuration, err := appconfig.LoadRequired(filepath.Join(dataDirectory, "config.json"))
	if err != nil {
		return err
	}
	return hook.Configure(executable, configuration.Integrations)
}

func requireSetup() error {
	dataDirectory, err := platform.AppDataDir()
	if err != nil {
		return err
	}
	_, err = appconfig.LoadRequired(filepath.Join(dataDirectory, "config.json"))
	return err
}

func helpCommand(arguments []string, output io.Writer) error {
	if len(arguments) == 0 {
		writeGlobalHelp(output)
		return nil
	}
	topic := strings.Join(arguments, " ")
	if !writeCommandHelp(output, topic) {
		return fmt.Errorf("unknown help topic %q", strings.Join(arguments, " "))
	}
	return nil
}

func writeGlobalHelp(output io.Writer) {
	fmt.Fprint(output, `Ragfy keeps a local knowledge base for Codex and Claude Code.

Usage:
  ragfy <command> [options]

Commands:
  setup       Configure Ragfy or reapply the saved client hooks
  status      Check setup, service health, model cache, hooks, and knowledge
  search      Find stored memories using a phrase
  sessions    List, inspect, or forget digested sessions
  recalls     Review the memories injected for earlier prompts
  ingest      Extract durable knowledge from files or supplied text
  update      Install the latest published release
  version     Print version and build information
  uninstall   Remove Ragfy; preserve local data unless --purge is used
  help        Show this help or detailed help for one command

Examples:
  ragfy setup
  ragfy setup hooks
  ragfy status --verbose
  ragfy search "How is authentication configured?"
  ragfy ingest ~/Documents/Knowledge
  ragfy ingest --text "Production uses PostgreSQL 17."

Run 'ragfy help <command>' for command-specific options.
`)
}

func writeCommandHelp(output io.Writer, command string) bool {
	help := map[string]string{
		"setup": `Usage:
  ragfy setup
  ragfy setup hooks

Run interactive setup. Choose harness or local knowledge generation.
Setup validates the configured models and clients, updates hooks, installs the
background service, and waits for health.
Use 'ragfy setup hooks' to reapply the saved integration selection without
running interactive setup again.
`,
		"status": `Usage: ragfy status [--verbose] [--json]

Show installation readiness and live service statistics.

Options:
  --verbose   Include executable, configuration, hook, cache, and endpoint paths
  --json      Emit the complete report as JSON for automation
`,
		"setup hooks": `Usage: ragfy setup hooks

Reapply the saved integration selection. Ragfy hooks are added for selected
clients and removed from deselected clients; unrelated hooks are preserved.
`,
		"search": `Usage: ragfy search [--project <name>] <phrase>

Search active memories using the same hybrid semantic and lexical retrieval used
by the prompt hook. Global memories and memories for the current directory name
are searched by default; --project overrides that project name.
`,
		"sessions": `Usage:
  ragfy sessions list [--json]
  ragfy sessions show <session-id> [--json]
  ragfy sessions forget <session-id> [--json]

List and inspect digested sessions and their preserved source versions and
knowledge records. Forget removes one session transactionally and reactivates
records that were superseded by knowledge from the forgotten session.
`,
		"recalls": `Usage:
  ragfy recalls list [--json]
  ragfy recalls show <recall-id> [--json]
  ragfy recalls explain <recall-id> [--json]
  ragfy recalls feedback <recall-id> <candidate-rank> useful|irrelevant [--json]

Review prompt recalls recorded by hooks, explain selected, already-present,
eligible, and cut candidates with their ranking scores, and mark an injected
result as useful or irrelevant. Use the candidate rank shown by show or explain
when submitting feedback.
`,
		"ingest": `Usage:
  ragfy ingest [--project <name>] [--provider codex|claude] <path>
  ragfy ingest [--project <name>] [--provider codex|claude] [--title <title>] --text <text>

Extract durable knowledge from .md, .rst, and .txt files or text supplied directly,
then validate, reconcile, and embed it using the same pipeline as session digest.
Directories are traversed recursively; empty and unsupported files, and files
larger than 40 MiB, are skipped. The normalized source is preserved for
traceability and safe reprocessing. Provider selection is automatic when only one
is configured. If both are configured, Codex is preferred; use --provider to
choose explicitly. A stable --title makes later text with the same provider and
project a new version of the same manual source.
`,
		"update": `Usage: ragfy update

Download the installer from the latest release and replace a direct installation
in its current prefix. Homebrew installations must use 'brew upgrade ragfy'.
`,
		"version": `Usage: ragfy version

Print the CLI version, commit, and build date.
`,
		"uninstall": `Usage: ragfy uninstall [--purge]

Remove the executable, service startup registration, and Ragfy hooks. The
database, downloaded models, configuration, and logs are preserved by default.
Use --purge to remove all local Ragfy data too.
`,
		"help": `Usage: ragfy help [command]

Show the command overview or detailed help for one command.
`,
	}
	text, found := help[command]
	if found {
		fmt.Fprint(output, text)
	}
	return found
}
