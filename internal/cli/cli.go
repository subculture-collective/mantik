package cli

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/commands"
	"git.subcult.tv/subculture-collective/mantik/internal/domain"
	"git.subcult.tv/subculture-collective/mantik/internal/replay"
	"git.subcult.tv/subculture-collective/mantik/internal/service"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/workerplan"
	"git.subcult.tv/subculture-collective/mantik/internal/workflow"
)

const defaultURL = "http://127.0.0.1:40880"

func Run(ctx context.Context, args []string, out, errOut io.Writer) error {
	if len(args) == 1 && args[0] == "version" {
		return runVersion(out)
	}
	if len(args) > 0 && args[0] == "book" {
		return runOwnerBook(ctx, args[1:], os.Stdin, out, errOut)
	}
	if len(args) > 0 && args[0] == "model-analyst" {
		return runModelAnalyst(ctx, args[1:], out, errOut)
	}
	if len(args) > 0 && args[0] == "forward-assessment" {
		return runForwardAssessment(ctx, args[1:], out, errOut)
	}
	if len(args) > 0 && args[0] == "daily-brief" {
		return runDailyBrief(ctx, args[1:], out, errOut)
	}
	if len(args) > 0 && args[0] == "forward-declaration" {
		return runForwardDeclaration(ctx, args[1:], out, errOut)
	}
	if len(args) > 0 && args[0] == "incubation" {
		return runIncubation(ctx, args[1:], out, errOut)
	}
	if len(args) > 0 && args[0] == "forward-trials" {
		return runForwardTrials(ctx, args[1:], out, errOut)
	}
	if len(args) > 0 && args[0] == "trial-collect" {
		return runTrialCollect(ctx, args[1:], out, errOut)
	}
	if len(args) > 0 && args[0] == "qual-collect" {
		return runQualCollect(ctx, args[1:], out, errOut)
	}
	if len(args) > 0 && args[0] == "safety-quotes" {
		return runSafetyQuotes(ctx, args[1:], out, errOut)
	}
	if len(args) > 0 && args[0] == "strategy-gate" {
		return runStrategyGate(ctx, args[1:], out, errOut)
	}
	if len(args) > 0 && args[0] == "programme" {
		return runProgramme(ctx, args[1:], out, errOut)
	}
	if len(args) > 0 && args[0] == "capped-risk" {
		return runCappedRisk(ctx, args[1:], out, errOut)
	}
	if len(args) > 0 && args[0] == "options-backfill" {
		return runOptionsBackfill(ctx, args[1:], out, errOut)
	}
	if len(args) > 0 && (args[0] == "stock-assets" || args[0] == "stock-universe") {
		return runStockUniverse(ctx, args[0], args[1:], out, errOut)
	}
	if len(args) > 0 && args[0] == "bars-backfill" {
		return runBarsBackfill(ctx, args[1:], out, errOut)
	}
	if len(args) > 0 && args[0] == "bars-coverage" {
		return runBarsCoverage(ctx, args[1:], out, errOut)
	}
	if len(args) > 0 && args[0] == "rates-backfill" {
		return runRatesBackfill(ctx, args[1:], out, errOut)
	}
	if len(args) > 0 && args[0] == "rtdsm-fetch" {
		return runRTDSMFetch(ctx, args[1:], out, errOut)
	}
	if len(args) > 0 && (args[0] == "kalshi-weather-predict" || args[0] == "kalshi-weather-settle" || args[0] == "kalshi-weather-calibration") {
		return runKalshiWeather(ctx, args[0], args[1:], out, errOut)

	}
	if len(args) > 0 && args[0] == "kalshi-book" {
		return runKalshiBook(ctx, args[1:], out, errOut)
	}
	if len(args) > 0 && args[0] == "kalshi-history-check" {
		return runKalshiHistoryCheck(ctx, args[1:], out, errOut)
	}
	if len(args) > 0 && args[0] == "kalshi-collect" {
		return runKalshiCollect(ctx, args[1:], out, errOut)
	}
	if len(args) > 0 && args[0] == "theory-outcomes" {
		return runTheoryOutcomes(ctx, args[1:], out, errOut)
	}
	if len(args) > 0 && args[0] == "research-desk" {
		return runResearchDesk(ctx, args[1:], out, errOut)
	}
	if len(args) > 0 && args[0] == "subscription-model" {
		return runSubscriptionModel(ctx, args[1:], out, errOut)
	}
	if len(args) > 0 && args[0] == "alpaca-paper" {
		return runAlpacaPaper(ctx, args[1:], out, errOut)
	}
	if len(args) > 0 && args[0] == "converse" {
		return runConverse(ctx, args[1:], os.Stdin, out, errOut)
	}
	if len(args) > 0 && args[0] == "paper-decision-draft-reconcile" {
		return runModelDecisionDraftReconcile(ctx, args[1:], out, errOut)
	}
	if len(args) > 0 && args[0] == "paper-research-loop" {
		return runPaperResearchLoop(ctx, args[1:], out, errOut)
	}
	if len(args) > 0 && args[0] == "paper-decision-draft" {
		return runModelDecisionDraft(ctx, args[1:], out, errOut)
	}
	if len(args) > 0 && args[0] == "supervision-mcp" {
		return runSupervisionMCP(ctx, args[1:], os.Stdin, out, errOut)
	}
	if len(args) > 0 && args[0] == "paper-attribution" {
		return runPaperAttribution(ctx, args[1:], out, errOut)
	}
	if len(args) > 0 && args[0] == "social-delay-profile" {
		return runSocialDelayProfile(ctx, args[1:], out, errOut)
	}
	if len(args) > 0 && (args[0] == "generated-candidate-register" || args[0] == "generated-candidate" || args[0] == "generated-candidates") {
		return runGeneratedCandidates(ctx, args[0], args[1:], out, errOut)
	}
	if len(args) > 0 && args[0] == "candidate-capture-inspect" {
		return runCandidateCapture(ctx, args[1:], out, errOut)
	}
	if len(args) > 0 && (args[0] == "candidate-worker-run" || args[0] == "candidate-worker-reconcile" || args[0] == "candidate-worker-capture") {
		return runRegisteredCandidate(ctx, args[0], args[1:], out, errOut)
	}
	if len(args) > 0 && (args[0] == "candidate-generation-plan" || args[0] == "candidate-generation-record" || args[0] == "candidate-generation-inspect") {
		return runCandidateGeneration(ctx, args[0], args[1:], out, errOut)
	}
	if len(args) > 0 && (args[0] == "candidate-worker-outcome-report" || args[0] == "candidate-worker-outcome" || args[0] == "candidate-worker-outcomes") {
		return runCandidateOutcomes(ctx, args[0], args[1:], out, errOut)
	}
	if len(args) > 0 && (args[0] == "candidate-generation-outcome-report" || args[0] == "candidate-generation-outcome" || args[0] == "candidate-generation-outcomes") {
		return runGenerationOutcomes(ctx, args[0], args[1:], out, errOut)
	}
	if len(args) > 0 && (args[0] == "candidate-generation-intent-start" || args[0] == "candidate-generation-intent" || args[0] == "candidate-generation-intents") {
		return runGenerationIntents(ctx, args[0], args[1:], out, errOut)
	}
	if len(args) > 0 && (args[0] == "candidate-worker-intent-start" || args[0] == "candidate-worker-intent" || args[0] == "candidate-worker-intents") {
		return runCandidateIntents(ctx, args[0], args[1:], out, errOut)
	}
	if len(args) > 0 && (args[0] == "candidate-register" || args[0] == "candidate-registration" || args[0] == "candidate-registrations" || args[0] == "candidate-dataset") {
		return runCandidateRegistry(ctx, args[0], args[1:], out, errOut)
	}
	if len(args) > 0 && (args[0] == "candidate-replay-plan" || args[0] == "candidate-replay-input") {
		return runCandidateReplay(ctx, args[0], args[1:], out, errOut)
	}
	if len(args) > 0 && (args[0] == "candidate-property-plan" || args[0] == "candidate-property-evaluate") {
		return runCandidateProperty(ctx, args[0], args[1:], out, errOut)
	}
	if len(args) > 0 && (args[0] == "candidate-attempt-run" || args[0] == "candidate-attempt-reconcile" || args[0] == "candidate-attempt-history") {
		return runCandidateJournal(ctx, args[0], args[1:], out, errOut)
	}
	if len(args) > 0 && (args[0] == "candidate-test-plan" || args[0] == "candidate-test-evaluate") {
		return runCandidateTest(ctx, args[0], args[1:], out, errOut)
	}
	if len(args) > 0 && (args[0] == "candidate-behavior-job" || args[0] == "candidate-behavior-launch" || args[0] == "candidate-behavior-reconcile" || args[0] == "candidate-behavior-result" || args[0] == "candidate-behavior-execute") {
		return runCandidateBehavior(ctx, args[0], args[1:], out, errOut)
	}
	if len(args) > 0 && (args[0] == "candidate-build-job" || args[0] == "candidate-build-launch" || args[0] == "candidate-build-reconcile" || args[0] == "candidate-build-result" || args[0] == "candidate-build-execute") {
		return runCandidateBuild(ctx, args[0], args[1:], out, errOut)
	}
	if len(args) > 0 && (args[0] == "candidate-seal" || args[0] == "candidate-inspect") {
		return runCandidate(ctx, args[0], args[1:], out, errOut)
	}
	if len(args) > 0 && (args[0] == "fixture-capital" || args[0] == "fixture-capital-bind") {
		return runFixtureCapital(ctx, args[0], args[1:], out, errOut)
	}
	if len(args) > 0 && (args[0] == "paper-ledger-record" || args[0] == "paper-ledger-rehearsal") {
		return runPaperLedgerRehearsal(ctx, args[0], args[1:], out, errOut)
	}
	if len(args) > 0 && args[0] == "paper-ledger-audit" {
		return runPaperLedger(ctx, args[1:], out, errOut)
	}
	if len(args) > 0 && args[0] == "paper-history" {
		return runPaperHistory(ctx, args[1:], out, errOut)
	}
	if len(args) > 0 && args[0] == "allocation-history" {
		return runAllocationHistory(ctx, args[1:], out, errOut)
	}
	if len(args) > 0 && args[0] == "allocation-history-index" {
		return runAllocationHistoryIndex(ctx, args[1:], out, errOut)
	}
	if len(args) > 0 && args[0] == "allocation-contribution" {
		return runAllocationContribution(ctx, args[1:], out, errOut)
	}
	if len(args) > 0 && (args[0] == "paper-decision-finalize" || args[0] == "paper-decision" || args[0] == "paper-decisions") {
		return runPaperDecision(ctx, args[0], args[1:], out, errOut)
	}
	if len(args) > 0 && (args[0] == "paper-strategy-register" || args[0] == "paper-strategy" || args[0] == "paper-strategies") {
		return runPaperStrategy(ctx, args[0], args[1:], out, errOut)
	}
	if len(args) > 0 && (args[0] == "allocation-policy-register" || args[0] == "allocation-policy" || args[0] == "allocation-policies") {
		return runAllocationPolicy(ctx, args[0], args[1:], out, errOut)
	}
	if len(args) > 0 && (args[0] == "paper-account-create" || args[0] == "paper-accounts" || args[0] == "paper-account") {
		return runPaperAccount(ctx, args[0], args[1:], out, errOut)
	}
	if len(args) > 0 && args[0] == "news-reviews" {
		return runReviewHistory(ctx, args[1:], out, errOut)
	}
	if len(args) > 0 && (args[0] == "trial-research-history" || args[0] == "hypothesis-research-history") {
		return runResearchHistory(ctx, args[0], args[1:], out, errOut)
	}
	if len(args) > 0 && (args[0] == "trial-worker-attempt-start" || args[0] == "trial-worker-attempt-report" || args[0] == "trial-worker-attempt" || args[0] == "trial-worker-attempts" || args[0] == "trial-worker-attempt-output") {
		return runExternalAttempt(ctx, args[0], args[1:], out, errOut)
	}
	if len(args) > 0 && (args[0] == "trial-worker-declare" || args[0] == "trial-worker" || args[0] == "trial-worker-input") {
		return runTrialWorker(ctx, args[0], args[1:], out, errOut)
	}
	if len(args) > 0 && (args[0] == "external-worker-job" || args[0] == "external-worker-launch" || args[0] == "external-worker-reconcile" || args[0] == "external-worker-result") {
		return runExternalWorker(ctx, args[0], args[1:], out, errOut)
	}
	if len(args) > 0 && (args[0] == "worker-launch" || args[0] == "worker-reconcile") {
		return runWorkerLaunch(ctx, args[0], args[1:], out, errOut)
	}
	if len(args) > 0 && (args[0] == "worker-job" || args[0] == "worker-execute" || args[0] == "worker-result") {
		return runResearchWorker(ctx, args[0], args[1:], out, errOut)
	}
	if len(args) > 0 && (args[0] == "trial-run-execute" || args[0] == "trial-run-resolve" || args[0] == "trial-run" || args[0] == "trial-assessment" || args[0] == "trial-assessments") {
		return runTrialExecution(ctx, args[0], args[1:], out, errOut)
	}
	if len(args) > 0 && (args[0] == "trial-attempt-start" || args[0] == "trial-attempt-cancel" || args[0] == "trial-attempt" || args[0] == "trial-attempts") {
		return runTrialAttempt(ctx, args[0], args[1:], out, errOut)
	}
	if len(args) > 0 && (args[0] == "hypothesis-trial-register" || args[0] == "hypothesis-trial" || args[0] == "hypothesis-trials" || args[0] == "hypothesis-assessments") {
		return runTrial(ctx, args[0], args[1:], out, errOut)
	}
	if len(args) > 0 && (args[0] == "hypothesis-publish" || args[0] == "hypothesis" || args[0] == "hypotheses") {
		return runHypothesisPublication(ctx, args[0], args[1:], out, errOut)
	}
	if len(args) > 0 && args[0] == "hypothesis-declare" {
		return runHypothesis(ctx, args[1:], out, errOut)
	}
	if len(args) > 0 && (args[0] == "news-review" || args[0] == "news-review-start" || args[0] == "news-review-complete") {
		return runNewsReview(ctx, args[0], args[1:], out, errOut)
	}
	if len(args) > 0 && args[0] == "research-review" {
		return runResearchReview(ctx, args[1:], out, errOut)
	}
	if len(args) > 0 && (args[0] == "news-submit" || args[0] == "news-cases" || args[0] == "news-record" || args[0] == "news-close") {
		return runNewsService(ctx, args[0], args[1:], out, errOut)
	}
	if len(args) > 0 && (args[0] == "news-retain" || args[0] == "news-journal" || args[0] == "news-inspect" || args[0] == "news-events") {
		return runNewsJournal(ctx, args[0], args[1:], out, errOut)
	}
	if len(args) > 0 && args[0] == "news-normalize" {
		return runNews(ctx, args[1:], out, errOut)
	}
	if len(args) > 0 && (args[0] == "news-switchyard-admit" || args[0] == "news-switchyard-admission") {
		return runSwitchyardCaptureAdmission(ctx, args[0], args[1:], out, errOut)
	}
	if len(args) > 0 && (args[0] == "news-local-admit" || args[0] == "news-local-admission") {
		return runLocalCaptureAdmission(ctx, args[0], args[1:], out, errOut)
	}
	if len(args) > 0 && (args[0] == "news-switchyard-import" || args[0] == "news-switchyard-capture" || args[0] == "news-switchyard-captures") {
		return runSwitchyardCaptures(ctx, args[0], args[1:], out, errOut)
	}
	if len(args) > 0 && (args[0] == "news-local-import" || args[0] == "news-local-capture" || args[0] == "news-local-captures") {
		return runLocalCaptures(ctx, args[0], args[1:], out, errOut)
	}
	if len(args) > 0 && (args[0] == "news-extraction-start" || args[0] == "news-extraction-complete" || args[0] == "news-extraction" || args[0] == "news-extractions") {
		return runNewsExtractions(ctx, args[0], args[1:], out, errOut)
	}
	if len(args) > 0 && (args[0] == "news-extraction-admit" || args[0] == "news-extraction-admission") {
		return runExtractionAdmission(ctx, args[0], args[1:], out, errOut)
	}
	if len(args) > 0 && args[0] == "news-extraction-evaluate" {
		return runExtractionEvaluation(ctx, args[1:], out, errOut)
	}
	if len(args) > 0 && args[0] == "news-switchyard-evaluate" {
		return runSwitchyardEvaluation(ctx, args[1:], out, errOut)
	}
	if len(args) > 0 && args[0] == "news-local-evaluate" {
		return runLocalEvaluation(ctx, args[1:], out, errOut)
	}
	if len(args) > 0 && args[0] == "news-switchyard-inspect" {
		return runCapturedInspection(ctx, args[1:], out, errOut, true)
	}
	if len(args) > 0 && args[0] == "news-extract-switchyard" {
		return runNewsExtractCaptured(ctx, args[1:], out, errOut, true)
	}
	if len(args) > 0 && args[0] == "news-local-inspect" {
		return runLocalInspection(ctx, args[1:], out, errOut)
	}
	if len(args) > 0 && args[0] == "news-extract-local" {
		return runNewsExtractLocal(ctx, args[1:], out, errOut)
	}
	if len(args) > 0 && args[0] == "news-extract" {
		return runNewsExtract(ctx, args[1:], out, errOut)
	}
	if len(args) > 0 && args[0] == "library" {
		return runLibrary(ctx, args[1:], out, errOut)
	}
	if len(args) > 0 && args[0] == "exceptions" {
		return runExceptions(ctx, args[1:], out, errOut)
	}
	if len(args) > 0 && args[0] == "cases" {
		return runCases(ctx, args[1:], out, errOut)
	}
	if len(args) > 0 && args[0] == "supervise" {
		return runSupervise(ctx, args[1:], out, errOut)
	}
	if len(args) > 0 && args[0] == "web" {
		return runWeb(ctx, args[1:], out, errOut)
	}
	if len(args) > 0 && args[0] == "tui" {
		// `mantik tui`: interactive Bubble Tea UI (line-based fallback off-TTY).
		return runTUI(ctx, args[1:], out, errOut)
	}
	if len(args) == 0 {
		// Bare `mantik` opens the interactive TUI against the default service.
		return runTUI(ctx, nil, out, errOut)
	}
	if len(args) > 0 && args[0] == "activity" {
		return runActivity(ctx, args[1:], out, errOut)
	}
	if len(args) > 0 && args[0] == "feed-coverage" {
		return runFeedCoverage(ctx, args[1:], out, errOut)
	}
	if len(args) > 0 && args[0] == "alpaca-publish" {
		return runAlpacaPublish(ctx, args[1:], out, errOut)
	}
	if len(args) > 0 && args[0] == "alpaca-collector-loop" {
		return runAlpacaCollectorLoop(ctx, args[1:], out, errOut)
	}
	if len(args) > 0 && (args[0] == "alpaca-run-collector" || args[0] == "alpaca-collector-status") {
		return runAlpacaCollector(ctx, args[0], args[1:], out, errOut)
	}
	if len(args) > 0 && (args[0] == "polygon-corporate-collect" || args[0] == "polygon-corporate-collection") {
		return runPolygonReference(ctx, args[0], args[1:], out, errOut)
	}
	if len(args) > 0 && (args[0] == "issuer-document-collect" || args[0] == "issuer-document") {
		return runIssuerDocuments(ctx, args[0], args[1:], out, errOut)
	}
	if len(args) > 0 && args[0] == "alpaca-coverage" {
		return runAlpacaCoverage(ctx, args[1:], out, errOut)
	}
	if len(args) > 0 && (args[0] == "alpaca-archive" || args[0] == "alpaca-archive-verify" || args[0] == "alpaca-restore") {
		return runAlpacaArchive(ctx, args[0], args[1:], out, errOut)
	}
	if len(args) > 0 && (args[0] == "alpaca-collect" || args[0] == "alpaca-collection" || args[0] == "alpaca-session" || args[0] == "alpaca-session-status") {
		return runAlpacaCollect(ctx, args[0], args[1:], out, errOut)
	}
	if len(args) > 0 && (args[0] == "operations" || args[0] == "readiness" || args[0] == "recover") {
		return runOperational(ctx, args[0], args[1:], out, errOut)
	}
	if len(args) > 0 && (args[0] == "trigger-register" || args[0] == "route-input" || args[0] == "close-routing-case") {
		return runRouting(ctx, args[0], args[1:], out, errOut)
	}
	if len(args) > 0 && (args[0] == "alpaca-retain" || args[0] == "alpaca-submit" || args[0] == "alpaca-journal") {
		return runAlpacaJournal(ctx, args[0], args[1:], out, errOut)
	}
	if len(args) > 0 && args[0] == "alpaca-normalize" {
		return runAlpaca(ctx, args[1:], out, errOut)
	}
	if len(args) > 0 && args[0] == "bluesky-watch" {
		return runBlueskyWatch(ctx, args[1:], out, errOut)
	}
	if len(args) > 0 && args[0] == "investigate" {
		return runInvestigate(ctx, args[1:], out, errOut)
	}
	if len(args) > 0 && args[0] == "research" {
		return runResearch(ctx, args[1:], out, errOut)
	}
	if len(args) > 0 && args[0] == "social-bluesky-resolve" {
		return runSocialBlueskyResolve(ctx, args[1:], out, errOut)
	}
	if len(args) > 0 && args[0] == "sec-cik-resolve" {
		return runSecCikResolve(ctx, args[1:], out, errOut)
	}
	if len(args) > 0 && args[0] == "experiment" {
		return runExperiment(ctx, args[1:], out, errOut)
	}
	if args[0] == "help" || args[0] == "--help" {
		_, err := fmt.Fprintln(out, commands.Help)
		return err
	}
	fs := flag.NewFlagSet(args[0], flag.ContinueOnError)
	fs.SetOutput(errOut)
	var apiURL, format, listen, datasetPath, cutoffText, datasetDigest, feedPolicyPath, corporateJournalPath, corporateJournalID string
	var references referenceJournals
	var daily dailyBarFlags
	var socialBluesky socialBlueskyFlags
	var secCopy secCopyFlags
	var followPaper followPaperFlags
	var followExit followExitFlags
	var paperAccount paperAccountFlags
	var scan marketScanFlags
	var check theoryCheckFlags
	var weather kalshiWeatherFlags
	var claims kalshiClaimsFlags
	var collect kalshiCollectFlags
	var cycle kalshiCycleFlags
	var exportDataset, automaticOutcomes, automaticEvaluations, automaticSocialResearch, automaticDecisions, automaticRetention bool
	switch args[0] {
	case "serve":
		fs.StringVar(&daily.universe, "daily-bars-universe", "", "opt-in reviewed stock-universe JSON for daily collection")
		fs.StringVar(&daily.credentials, "daily-bars-credentials-file", "", "mode-0600 Alpaca credentials JSON")
		fs.StringVar(&daily.journal, "daily-bars-journal", "", "dedicated absolute private daily collection journal")
		fs.StringVar(&daily.start, "daily-bars-start", "", "inclusive UTC date for missing-session catch-up")
		fs.BoolVar(&scan.enabled, "market-scan", false, "scan the listed US market after each session's close and record the session's movers for research; no trading authority")
		fs.StringVar(&scan.credentials, "market-scan-credentials-file", "", "mode-0600 Alpaca credentials JSON for the market scan")
		fs.StringVar(&scan.journal, "market-scan-journal", "", "dedicated absolute private journal for the market scan's provider responses")
		fs.StringVar(&scan.at, "market-scan-at", "16:30", "New York time to scan each session, 16:15–23:59")
		fs.BoolVar(&check.enabled, "theory-check", false, "run each kept theory through the engine on five years of stored daily bars and record it as a lead or dropped; a filter, not evidence; no trading authority (uses market-scan-credentials-file)")
		fs.StringVar(&check.journal, "theory-check-journal", "", "dedicated absolute private journal for the history check's provider responses")
		fs.StringVar(&check.cash, "theory-check-cash", "", "opening cash of each history-check run in dollars (default 1000)")
		fs.BoolVar(&weather.enabled, "kalshi-weather", false, "forecast each supported next-day Kalshi weather market from 10:00 New York time and record Kalshi's result after it settles; research only, no trading authority")
		fs.StringVar(&weather.journal, "kalshi-weather-journal", "", "dedicated absolute private journal for the weather worker's Kalshi, NOAA and Open-Meteo responses")
		fs.BoolVar(&claims.enabled, "kalshi-claims", false, "forecast each open weekly jobless-claims Kalshi market (KXJOBLESSCLAIMS) once the prior week's advance figure is out, read DOL's weekly claims report daily, and record Kalshi's result after it settles; research only, no trading authority")
		fs.StringVar(&claims.journal, "kalshi-claims-journal", "", "dedicated absolute private journal for the claims worker's Kalshi and DOL responses")
		fs.BoolVar(&collect.enabled, "kalshi-collect", false, "collect every page of open Kalshi markets, each market's event and its current book for each series in scope on an interval; public data only, no trading authority")
		fs.StringVar(&collect.series, "kalshi-series", strings.Join(service.DefaultKalshiCollectSeries, ","), "comma-separated Kalshi series tickers the collection worker reads")
		fs.StringVar(&collect.journal, "kalshi-journal", "", "dedicated absolute private journal for the collection worker's Kalshi responses")
		fs.DurationVar(&collect.interval, "kalshi-collect-interval", service.DefaultKalshiCollectInterval, "how often the collection worker runs, at least 1m")
		fs.BoolVar(&cycle.enabled, "kalshi-cycle", false, "run each sleeve of a Kalshi paper book on an interval: taker fills, expiry, settlement and each sleeve's recipe under its safety checks; paper money only, no model, no real order")
		fs.StringVar(&cycle.book, "kalshi-cycle-book", "", "Kalshi paper book the cycle runs (required with --kalshi-cycle)")
		fs.DurationVar(&cycle.interval, "kalshi-cycle-interval", service.DefaultKalshiCycleInterval, "how often the cycle runs, at least 1m")
		fs.StringVar(&socialBluesky.journal, "social-bluesky-journal", "", "dedicated absolute private Bluesky acquisition journal; enables live public Bluesky intake")
		fs.StringVar(&socialBluesky.origin, "social-bluesky-origin", "", "optional Bluesky AppView HTTP origin override (defaults to public.api.bsky.app)")
		fs.StringVar(&secCopy.journal, "sec-copy-journal", "", "dedicated absolute private SEC acquisition journal; enables live EDGAR copy intake")
		fs.StringVar(&secCopy.userAgent, "sec-edgar-user-agent", "", "EDGAR declared User-Agent in the form \"Name contact@example.com\" (required with sec-copy-journal)")
		fs.StringVar(&secCopy.origin, "sec-edgar-origin", "", "optional EDGAR HTTP origin override for both data.sec.gov and www.sec.gov (defaults to production)")
		fs.BoolVar(&secCopy.market, "sec-market-filings", false, "read Form 4 insider filings for every US issuer and open research-only cases for large open-market insider purchases; requires sec-copy-journal and sec-edgar-user-agent")
		fs.StringVar(&paperAccount.credentials, "paper-account-credentials-file", "", "mode-0600 Alpaca paper credentials JSON for the read-only account view")
		fs.StringVar(&paperAccount.account, "paper-account-id", "", "expected paper account ID for the read-only account view")
		fs.StringVar(&followPaper.journal, "follow-paper-journal", "", "dedicated absolute private paper journal for placing retained follow intents")
		fs.StringVar(&followPaper.credentials, "follow-paper-credentials-file", "", "mode-0600 Alpaca paper credentials JSON for follow placement")
		fs.StringVar(&followPaper.account, "follow-paper-account-id", "", "expected paper account ID for follow placement")
		fs.BoolVar(&followExit.automatic, "automatic-follow-exits", false, "automatically place due exits for filled follow placements at their holding deadline or stop; requires the follow paper flags, a follow-exit quotes file and a follow-exit fee")
		fs.StringVar(&followExit.quotesFile, "follow-exit-quotes-file", "", "absolute independent quotes JSON file (same format as the incubation safety quotes file) for automatic follow exits")
		fs.StringVar(&followExit.fee, "follow-exit-fee", "", "fee reserve for automatic follow exit orders (required with --automatic-follow-exits)")
		fs.StringVar(&corporateJournalPath, "corporate-source-journal", "", "optional existing private journal for verified corporate acquisition reads")
		fs.StringVar(&corporateJournalID, "corporate-source-journal-id", "", "expected identity of the configured corporate acquisition journal")
		fs.StringVar(&references.polygonPath, "polygon-reference-journal", "", "optional existing private Polygon reference journal for custody imports")
		fs.StringVar(&references.polygonID, "polygon-reference-journal-id", "", "expected identity of the configured Polygon reference journal")
		fs.StringVar(&references.issuerPath, "issuer-document-journal", "", "optional existing private issuer-document journal for custody imports")
		fs.StringVar(&references.issuerID, "issuer-document-journal-id", "", "expected identity of the configured issuer-document journal")
		fs.BoolVar(&automaticDecisions, "automatic-paper-decisions", false, "automatically finalize decisions on new quotes for declared strategies and compare entry candidates; no admission authority beyond the allocation owner's")
		fs.BoolVar(&automaticSocialResearch, "automatic-social-research", false, "dispatch retained social/copy requests into research-only cases; no provider or financial authority")
		fs.BoolVar(&automaticEvaluations, "automatic-paper-evaluations", false, "automatically retain post-deadline necessary-check assessments; no admission authority")
		fs.BoolVar(&automaticRetention, "automatic-paper-retention", false, "automatically archive and retire sealed paper records and rotate feed sources before active limits are reached; no admission authority")
		fs.BoolVar(&automaticOutcomes, "automatic-paper-outcomes", false, "automatically retain sealed forward quote outcomes; no admission authority")
		fs.StringVar(&feedPolicyPath, "feed-readiness-policy", "", "optional receiver-bound feed readiness policy JSON file")
		fs.StringVar(&listen, "listen", "127.0.0.1:40880", "listen address; non-loopback requires MANTIK_API_TOKEN")
	case "demo":
		fs.StringVar(&apiURL, "api-url", "", "service URL; omit for in-memory demo")
	case "status", "observe":
		fs.StringVar(&apiURL, "api-url", defaultURL, "service URL")
	case "replay":
		fs.StringVar(&datasetPath, "dataset", "", "sealed dataset JSON file; omit for the synthetic fixture")
		fs.StringVar(&datasetDigest, "dataset-sha256", "", "expected content identity (required with dataset)")
		fs.StringVar(&cutoffText, "cutoffs", "", "comma-separated, strictly increasing RFC3339 cutoffs (required for replay)")
		fs.BoolVar(&exportDataset, "export-dataset", false, "print the built-in sealed synthetic dataset without replay")
	default:
		return fmt.Errorf("unknown command %q", args[0])
	}
	if args[0] == "status" {
		fs.StringVar(&format, "format", "table", "table or json")
	}
	if err := fs.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("unexpected positional arguments")
	}
	if args[0] == "serve" {
		return serve(ctx, listen, feedPolicyPath, automaticOutcomes, automaticEvaluations, automaticSocialResearch, automaticDecisions, automaticRetention, corporateJournalPath, corporateJournalID, references, daily, socialBluesky, secCopy, followPaper, followExit, paperAccount, scan, check, weather, claims, collect, cycle)
	}
	if args[0] == "replay" {
		if exportDataset {
			if datasetPath != "" || cutoffText != "" || datasetDigest != "" {
				return errors.New("export-dataset cannot be combined with dataset or cutoffs")
			}
			d, err := replay.FixtureDataset()
			if err != nil {
				return err
			}
			return emit(out, d)
		}
		d, err := replay.FixtureDataset()
		if (datasetPath == "") != (datasetDigest == "") {
			return errors.New("dataset and dataset-sha256 must be provided together")
		}
		if datasetPath != "" {
			file, openErr := os.Open(datasetPath)
			if openErr != nil {
				return openErr
			}
			d, err = replay.Read(file)
			closeErr := file.Close()
			if err == nil {
				err = closeErr
			}
		}
		if err != nil {
			return err
		}
		if datasetDigest != "" && d.SHA256 != datasetDigest {
			return errors.New("dataset does not match the expected content identity")
		}
		if cutoffText == "" {
			return errors.New("replay requires explicit cutoffs")
		}
		var cutoffs []time.Time
		for _, value := range strings.Split(cutoffText, ",") {
			at, err := time.Parse(time.RFC3339Nano, value)
			if err != nil {
				return fmt.Errorf("invalid replay cutoff %q", value)
			}
			cutoffs = append(cutoffs, at)
		}
		result, err := replay.Run(ctx, d, replay.FixturePins(), cutoffs)
		if err != nil {
			return err
		}
		return emit(out, result)
	}
	if apiURL != "" {
		u, err := url.Parse(apiURL)
		if err != nil || u.Scheme != "http" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Path != "" && u.Path != "/" {
			return errors.New("api-url must be an HTTP origin without credentials or a path")
		}
	}
	switch args[0] {
	case "demo":
		var snapshot domain.Snapshot
		if apiURL == "" {
			store := storage.NewMemory()
			for _, o := range workflow.Fixtures() {
				if _, err := store.Ingest(ctx, o); err != nil {
					return err
				}
			}
			var err error
			snapshot, err = store.Snapshot(ctx)
			if err != nil {
				return err
			}
		} else {
			for _, o := range workflow.Fixtures() {
				var receipt domain.Receipt
				if err := request(ctx, apiURL, "/v1/observations", o, &receipt); err != nil {
					return err
				}
			}
			if err := request(ctx, apiURL, "/v1/status", nil, &snapshot); err != nil {
				return err
			}
		}
		return emit(out, snapshot)
	case "status":
		if format != "json" && format != "table" {
			return errors.New("format must be table or json")
		}
		var snapshot domain.Snapshot
		if err := request(ctx, apiURL, "/v1/status", nil, &snapshot); err != nil {
			return err
		}
		if format == "json" {
			return emit(out, snapshot)
		}
		_, err := fmt.Fprintf(out, "MODE          %s\nCASE          %s\nSTATE         %s\nOBSERVATIONS  %d\nEVENTS        %d\n", snapshot.Mode, snapshot.State.Case.ID, snapshot.State.Case.Status, snapshot.ObservationCount, len(snapshot.Events))
		if err != nil {
			return err
		}
		if exit := snapshot.State.Case.Exit; exit != nil {
			_, err = fmt.Fprintf(out, "REALIZED PNL  %d cents (synthetic, zero costs)\n", exit.RealizedPnLCents)
		}
		return err
	case "observe":
		decoder := json.NewDecoder(io.LimitReader(os.Stdin, 16385))
		decoder.DisallowUnknownFields()
		var o domain.Observation
		if err := decoder.Decode(&o); err != nil {
			return errors.New("invalid observation JSON on stdin")
		}
		if err := decoder.Decode(new(any)); err != io.EOF {
			return errors.New("expected one observation on stdin")
		}
		var receipt domain.Receipt
		if err := request(ctx, apiURL, "/v1/observations", o, &receipt); err != nil {
			return err
		}
		return emit(out, receipt)
	}
	return nil
}

type referenceJournals struct{ polygonPath, polygonID, issuerPath, issuerID string }

func serve(ctx context.Context, listen, policyPath string, automaticOutcomes, automaticEvaluations, automaticSocialResearch, automaticDecisions, automaticRetention bool, corporateJournalPath, corporateJournalID string, references referenceJournals, daily dailyBarFlags, socialBluesky socialBlueskyFlags, secCopyFlags secCopyFlags, followPaper followPaperFlags, followExit followExitFlags, paperAccount paperAccountFlags, scan marketScanFlags, check theoryCheckFlags, weather kalshiWeatherFlags, claims kalshiClaimsFlags, collect kalshiCollectFlags, cycle kalshiCycleFlags) error {
	bars, dailyJournal, err := openDailyBars(daily)
	if err != nil {
		return err
	}
	if dailyJournal != nil {
		defer func() { _ = dailyJournal.Close() }()
	}
	scan.shared = check.enabled
	scanWorker, scanJournal, err := openMarketScan(scan)
	if err != nil {
		return err
	}
	if scanJournal != nil {
		defer func() { _ = scanJournal.Close() }()
	}
	checkWorker, checkJournal, err := openTheoryCheck(check, scan.credentials)
	if err != nil {
		return err
	}
	if checkJournal != nil {
		defer func() { _ = checkJournal.Close() }()
	}
	weatherWorker, weatherClient, err := openKalshiWeather(weather)
	if err != nil {
		return err
	}
	if weatherClient != nil {
		defer func() { _ = weatherClient.Close() }()
	}
	claimsWorker, claimsClient, err := openKalshiClaims(claims)
	if err != nil {
		return err
	}
	if claimsClient != nil {
		defer func() { _ = claimsClient.Close() }()
	}
	collectWorker, collectClient, err := openKalshiCollect(collect)
	if err != nil {
		return err
	}
	if collectClient != nil {
		defer func() { _ = collectClient.Close() }()
	}
	cycleWorker, err := openKalshiCycle(cycle)
	if err != nil {
		return err
	}
	accountReader, market, err := openPaperAccount(paperAccount)
	if err != nil {
		return err
	}
	var stocks service.StockChecker
	if market != nil { // a nil pointer in the interface would not be nil
		stocks = market
	}
	blueskyWorker, blueskyJournal, err := openSocialBluesky(socialBluesky, automaticSocialResearch, stocks)
	if err != nil {
		return err
	}
	if blueskyJournal != nil {
		defer func() { _ = blueskyJournal.Close() }()
	}
	secWorker, secMarket, secJournal, err := openSecCopy(secCopyFlags)
	if err != nil {
		return err
	}
	if secJournal != nil {
		defer func() { _ = secJournal.Close() }()
	}
	followBroker, followJournal, err := openFollowBroker(followPaper)
	if err != nil {
		return err
	}
	if followJournal != nil {
		defer func() { _ = followJournal.Close() }()
	}
	var followExitWorker *service.FollowExitWorker
	if followExit.automatic {
		if followBroker == nil {
			return errors.New("--automatic-follow-exits requires --follow-paper-journal, --follow-paper-credentials-file and --follow-paper-account-id")
		}
		if !filepath.IsAbs(followExit.quotesFile) || followExit.fee == "" {
			return errors.New("--automatic-follow-exits requires an absolute --follow-exit-quotes-file and a --follow-exit-fee")
		}
		followExitWorker, err = service.NewFollowExitWorker(incubationSafetyFile(followExit.quotesFile), followBroker, followExit.fee)
		if err != nil {
			return err
		}
	} else if followExit.quotesFile != "" || followExit.fee != "" {
		return errors.New("--follow-exit-quotes-file and --follow-exit-fee require --automatic-follow-exits")
	}
	var acquisitions *service.CorporateAcquisitionReader
	if corporateJournalPath != "" || corporateJournalID != "" {
		var err error
		acquisitions, err = service.OpenCorporateAcquisitionReader(corporateJournalPath, corporateJournalID)
		if err != nil {
			return err
		}
		defer acquisitions.Close()
	}
	var referenceReader *service.CorporateReferenceReader
	if references != (referenceJournals{}) {
		var err error
		referenceReader, err = service.OpenCorporateReferenceReader(references.polygonPath, references.polygonID, references.issuerPath, references.issuerID)
		if err != nil {
			return err
		}
		defer referenceReader.Close()
	}
	var policy *service.FeedReadinessPolicy
	if policyPath != "" {
		file, err := os.Open(policyPath)
		if err != nil {
			return err
		}
		parsed, readErr := service.ReadFeedReadinessPolicy(file)
		closeErr := file.Close()
		if err := errors.Join(readErr, closeErr); err != nil {
			return err
		}
		policy = parsed
	}

	host, _, err := net.SplitHostPort(listen)
	token := os.Getenv("MANTIK_API_TOKEN")
	if err != nil || net.ParseIP(host) == nil {
		return errors.New("serve requires a numeric IP listen address")
	}
	if !net.ParseIP(host).IsLoopback() && len(token) < 16 {
		return errors.New("non-loopback serve requires MANTIK_API_TOKEN of at least 16 characters")
	}
	interval := time.Second
	if value := os.Getenv("MANTIK_TIMER_INTERVAL"); value != "" {
		interval, err = time.ParseDuration(value)
		if err != nil || interval < 100*time.Millisecond || interval > time.Minute {
			return errors.New("MANTIK_TIMER_INTERVAL must be between 100ms and 1m")
		}
	}
	gate, err := service.NewFixtureActionGate(os.Getenv("MANTIK_FIXTURE_GATE_DIR"), os.Getenv("MANTIK_FIXTURE_ACTION_GATE"))
	if err != nil {
		return err
	}
	if gate != nil {
		slog.Warn("fixture action gate enabled; delivery may deliberately stall", "stage", os.Getenv("MANTIK_FIXTURE_ACTION_GATE"))
	}
	workerID := "worker-" + rand.Text()
	databaseURL := os.Getenv("DATABASE_URL")
	if databaseURL == "" {
		return errors.New("DATABASE_URL is required for serve")
	}
	openCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	store, err := storage.OpenPostgresWithPortfolioEvaluator(openCtx, databaseURL, service.EvaluateOwnedPaperPortfolio, service.EvaluateQualificationCollection)
	cancel()
	if err != nil {
		return err
	}
	defer store.Close()
	// Paper entry execution is opt-in. Once v16 records exist, allocation
	// replay needs it and fails closed without it.
	// With it on, the execution worker steps every open book, so protective
	// exits do not wait for a comparison or a caller's step.
	execution := false
	switch os.Getenv("MANTIK_PAPER_EXECUTION") {
	case "":
	case "on":
		if err := store.EnablePaperExecution(service.SelectPaperExecutionQuotes); err != nil {
			return err
		}
		execution = true
	default:
		return errors.New("MANTIK_PAPER_EXECUTION must be empty or on")
	}
	runtime, journal, err := openPortfolioRuntime(os.Getenv("MANTIK_PORTFOLIO_RUNTIME_FILE"))
	if err != nil {
		return err
	}
	if journal != nil {
		defer func() {
			if err := journal.Close(); err != nil {
				slog.Error("portfolio journal close failed")
			}
		}()
	}
	options := service.ServiceOptions{
		PortfolioRuntime:      runtime,
		PortfolioOverviewFile: os.Getenv("MANTIK_PORTFOLIO_OVERVIEW_FILE"),

		Policy:        policy,
		Acquisitions:  acquisitions,
		References:    referenceReader,
		Daily:         bars,
		Bluesky:       blueskyWorker,
		SecCopy:       secWorker,
		SecMarket:     secMarket,
		PaperBroker:   followBroker,
		FollowExit:    followExitWorker,
		MarketScan:    scanWorker,
		TheoryCheck:   checkWorker,
		KalshiWeather: weatherWorker,
		KalshiClaims:  claimsWorker,
		KalshiCollect: collectWorker,
		KalshiCycle:   cycleWorker,
	}
	if accountReader != nil { // a nil pointer in the interface would not be nil
		options.PaperAccount = accountReader
		options.Market = market
	}
	handler, err := service.HandlerWithOptions(store, token, service.WallClock{}, options)
	if err != nil {
		return err
	}
	listener, err := net.Listen("tcp", listen)
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	workerCtx, stopWorker := context.WithCancel(ctx)
	portfolioDone := make(chan struct{})
	if runtime != nil {
		go func() { defer close(portfolioDone); runtime.Run(workerCtx, store, service.WallClock{}) }()
	} else {
		close(portfolioDone)
	}
	workerDone := make(chan struct{})
	go func() {
		defer close(workerDone)
		service.RunTimerWorker(workerCtx, store, workerID, service.WallClock{}, interval, 30*time.Second)
	}()
	actionDone := make(chan struct{})
	go func() {
		defer close(actionDone)
		service.RunActionWorkerWithFixtureGate(workerCtx, store, workerID+"-actions", service.WallClock{}, interval, 30*time.Second, gate)
	}()
	outcomeDone := make(chan struct{})
	if automaticOutcomes {
		go func() {
			defer close(outcomeDone)
			service.RunPaperOutcomeWorker(workerCtx, store, workerID+"-outcomes", service.WallClock{})
		}()
	} else {
		close(outcomeDone)
	}
	evaluationDone := make(chan struct{})
	if automaticEvaluations {
		go func() {
			defer close(evaluationDone)
			service.RunPaperEvaluationWorker(workerCtx, store, workerID+"-evaluations", service.WallClock{})
		}()
	} else {
		close(evaluationDone)
	}
	socialDone := make(chan struct{})
	if automaticSocialResearch {
		go func() {
			defer close(socialDone)
			service.RunSocialResearchWorker(workerCtx, store, workerID+"-social", service.WallClock{})
		}()
	} else {
		close(socialDone)
	}
	decisionDone := make(chan struct{})
	if automaticDecisions {
		go func() {
			defer close(decisionDone)
			service.RunPaperDecisionWorker(workerCtx, store, workerID+"-decisions", service.WallClock{})
		}()
	} else {
		close(decisionDone)
	}
	executionDone := make(chan struct{})
	if execution {
		go func() {
			defer close(executionDone)
			service.RunPaperExecutionWorker(workerCtx, store, workerID+"-execution", service.WallClock{})
		}()
	} else {
		close(executionDone)
	}
	dailyDone := make(chan struct{})
	if bars != nil {
		go func() { defer close(dailyDone); bars.Run(workerCtx, store, service.WallClock{}) }()
	} else {
		close(dailyDone)
	}
	scanDone := make(chan struct{})
	if scanWorker != nil {
		go func() { defer close(scanDone); scanWorker.Run(workerCtx, store, service.WallClock{}) }()
	} else {
		close(scanDone)
	}
	checkDone := make(chan struct{})
	if checkWorker != nil {
		go func() { defer close(checkDone); checkWorker.Run(workerCtx, store, service.WallClock{}) }()
	} else {
		close(checkDone)
	}
	weatherDone := make(chan struct{})
	if weatherWorker != nil {
		go func() { defer close(weatherDone); weatherWorker.Run(workerCtx, store, service.WallClock{}) }()
	} else {
		close(weatherDone)
	}
	claimsDone := make(chan struct{})
	if claimsWorker != nil {
		go func() { defer close(claimsDone); claimsWorker.Run(workerCtx, store, service.WallClock{}) }()
	} else {
		close(claimsDone)
	}
	collectDone := make(chan struct{})
	if collectWorker != nil {
		go func() { defer close(collectDone); collectWorker.Run(workerCtx, store, service.WallClock{}) }()
	} else {
		close(collectDone)
	}
	cycleDone := make(chan struct{})
	if cycleWorker != nil {
		go func() { defer close(cycleDone); cycleWorker.Run(workerCtx, store, service.WallClock{}) }()
	} else {
		close(cycleDone)
	}
	blueskyDone := make(chan struct{})
	if blueskyWorker != nil {
		go func() { defer close(blueskyDone); blueskyWorker.Run(workerCtx, store, service.WallClock{}) }()
	} else {
		close(blueskyDone)
	}
	secDone := make(chan struct{})
	if secWorker != nil {
		go func() { defer close(secDone); secWorker.Run(workerCtx, store, service.WallClock{}) }()
	} else {
		close(secDone)
	}
	secMarketDone := make(chan struct{})
	if secMarket != nil {
		go func() { defer close(secMarketDone); secMarket.Run(workerCtx, store, service.WallClock{}) }()
	} else {
		close(secMarketDone)
	}
	followExitDone := make(chan struct{})
	if followExitWorker != nil {
		go func() { defer close(followExitDone); followExitWorker.Run(workerCtx, store, service.WallClock{}) }()
	} else {
		close(followExitDone)
	}
	retentionDone := make(chan struct{})
	if automaticRetention {
		go func() {
			defer close(retentionDone)
			service.RunPaperRetentionWorker(workerCtx, store, workerID+"-retention", service.WallClock{})
		}()
	} else {
		close(retentionDone)
	}
	defer func() {
		stopWorker()
		<-portfolioDone
		<-followExitDone
		<-secMarketDone
		<-secDone
		<-blueskyDone
		<-dailyDone
		<-scanDone
		<-checkDone
		<-weatherDone
		<-claimsDone
		<-collectDone
		<-cycleDone
		<-retentionDone
		<-workerDone
		<-actionDone
		<-outcomeDone
		<-evaluationDone
		<-socialDone
		<-executionDone
		<-decisionDone
	}()
	server := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 10 * time.Second, IdleTimeout: 60 * time.Second}
	finished := make(chan error, 1)
	go func() { finished <- server.Serve(listener) }()
	select {
	case err := <-finished:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
		shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer shutdownCancel()
		if err := server.Shutdown(shutdownCtx); err != nil {
			_ = server.Close()
			return err
		}
		return nil
	}
}

func request(ctx context.Context, base, path string, input, output any) error {
	return requestWithQuery(ctx, base, path, input, output, nil, 8<<20)
}

type httpFailure struct {
	Status  int
	Code    string
	Message string
}

func (e *httpFailure) Error() string { return fmt.Sprintf("Mantik HTTP %d: %s", e.Status, e.Message) }

// HTTPStatus is the status the service answered with.
func (e *httpFailure) HTTPStatus() int { return e.Status }

func requestWithQuery(ctx context.Context, base, path string, input, output any, query url.Values, limit int64) error {
	return requestBounded(ctx, base, path, input, output, query, limit, false)
}

func requestBounded(ctx context.Context, base, path string, input, output any, query url.Values, limit int64, strict bool) error {
	return requestBoundedWithTimeout(ctx, base, path, input, output, query, limit, strict, 10*time.Second)
}

func requestBoundedWithTimeout(ctx context.Context, base, path string, input, output any, query url.Values, limit int64, strict bool, timeout time.Duration) error {
	method := http.MethodGet
	var body io.Reader
	if input != nil {
		raw, err := json.Marshal(input)
		if err != nil {
			return err
		}
		body = bytes.NewReader(raw)
		method = http.MethodPost
	}
	u, err := url.Parse(base)
	if err != nil {
		return err
	}
	u.Path = path
	if query != nil {
		u.RawQuery = query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), body)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if token := os.Getenv("MANTIK_API_TOKEN"); token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	client := &http.Client{Timeout: timeout, CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		return errors.New("cannot reach Mantik service")
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		var failure struct {
			Error string `json:"error"`
			Code  string `json:"code"`
		}
		_ = json.NewDecoder(io.LimitReader(res.Body, 16384)).Decode(&failure)
		return &httpFailure{Status: res.StatusCode, Code: failure.Code, Message: failure.Error}
	}
	if strict {
		raw, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
		if err != nil {
			return err
		}
		return workerplan.ReadBoundedShape(raw, output, int(limit))
	}
	return json.NewDecoder(io.LimitReader(res.Body, limit)).Decode(output)
}

func emit(out io.Writer, value any) error {
	encoder := json.NewEncoder(out)
	encoder.SetIndent("", "  ")
	return encoder.Encode(value)
}
