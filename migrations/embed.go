package migrations

import _ "embed"

//go:embed 0001_bootstrap.sql
var Bootstrap string

//go:embed 0002_trigger_routing.sql
var TriggerRouting string

// IndependentTimers installs durable clock and audit-source contracts.
//
//go:embed 0003_independent_timers.sql
var IndependentTimers string

// DurableActions installs fenced delivery and independent fixture effects.
//
//go:embed 0004_durable_actions.sql
var DurableActions string

// OperationalReadiness adds worker evidence and guards exception metadata.
//
//go:embed 0005_operational_readiness.sql
var OperationalReadiness string

// AttributedRouting fences writers that cannot retain market-input provenance.
//
//go:embed 0006_attributed_routing.sql
var AttributedRouting string

// ResearchReceiver installs persistent identity for fenced research submission.
//
//go:embed 0007_research_receiver.sql
var ResearchReceiver string

// FeedCollectors retains immutable registrations and fenced ownership receipts.
//
//go:embed 0008_feed_collectors.sql
var FeedCollectors string

//go:embed 0009_collector_admissions.sql
var CollectorAdmissions string

//go:embed 0010_feed_evidence.sql
var FeedEvidence string

//go:embed 0011_news_cases.sql
var NewsCases string

//go:embed 0012_news_reviews.sql
var NewsReviews string

//go:embed 0013_hypothesis_publications.sql
var HypothesisPublications string

//go:embed 0014_hypothesis_trials.sql
var HypothesisTrials string

//go:embed 0015_trial_attempt_intents.sql
var TrialAttemptIntents string

//go:embed 0016_native_trial_runs.sql
var NativeTrialRuns string

//go:embed 0017_external_trial_jobs.sql
var ExternalTrialJobs string

//go:embed 0018_external_trial_attempts.sql
var ExternalTrialAttempts string

//go:embed 0019_review_profiles.sql
var ReviewProfiles string

//go:embed 0020_review_hypothesis_inventories.sql
var ReviewHypothesisInventories string

//go:embed 0021_news_extractions.sql
var NewsExtractions string

//go:embed 0022_reviewed_extraction_admissions.sql
var ReviewedExtractionAdmissions string

//go:embed 0023_local_extraction_captures.sql
var LocalExtractionCaptures string

//go:embed 0024_local_capture_admissions.sql
var LocalCaptureAdmissions string

//go:embed 0025_switchyard_extraction_captures.sql
var SwitchyardExtractionCaptures string

//go:embed 0026_switchyard_capture_admissions.sql
var SwitchyardCaptureAdmissions string

//go:embed 0027_paper_accounts.sql
var PaperAccounts string

//go:embed 0028_paper_ledger_rehearsals.sql
var PaperLedgerRehearsals string

//go:embed 0029_fixture_capital.sql
var FixtureCapital string

//go:embed 0030_candidate_registrations.sql
var CandidateRegistrations string

//go:embed 0031_candidate_worker_intents.sql
var CandidateWorkerIntents string

//go:embed 0032_candidate_worker_outcomes.sql
var CandidateWorkerOutcomes string

//go:embed 0033_candidate_generation_intents.sql
var CandidateGenerationIntents string

//go:embed 0034_candidate_generation_outcomes.sql
var CandidateGenerationOutcomes string

//go:embed 0035_generated_candidate_links.sql
var GeneratedCandidateLinks string

//go:embed 0036_allocation_policies.sql
var AllocationPolicies string

//go:embed 0037_paper_strategies.sql
var PaperStrategies string

//go:embed 0038_paper_decisions.sql
var PaperDecisions string

//go:embed 0039_owned_allocations.sql
var OwnedAllocations string

//go:embed 0040_paper_outcomes.sql
var PaperOutcomes string

//go:embed 0041_social_watches.sql
var SocialWatches string

//go:embed 0042_owned_admission_checks.sql
var OwnedAdmissionChecks string

//go:embed 0043_owned_execution_costs.sql
var OwnedExecutionCosts string

//go:embed 0044_owned_protective_funding.sql
var OwnedProtectiveFunding string

//go:embed 0045_decision_reviews.sql
var DecisionReviews string

//go:embed 0046_paper_evaluation_declarations.sql
var PaperEvaluationDeclarations string

//go:embed 0047_owned_admission_bindings.sql
var OwnedAdmissionBindings string

//go:embed 0048_owned_evaluation_context.sql
var OwnedEvaluationContext string

//go:embed 0049_complete_evaluation_captures.sql
var CompleteEvaluationCaptures string

//go:embed 0050_paper_evaluation_assessments.sql
var PaperEvaluationAssessments string

//go:embed 0051_allocation_assessment_context.sql
var AllocationAssessmentContext string

//go:embed 0052_assessment_decision_readiness.sql
var AssessmentDecisionReadiness string

//go:embed 0053_owned_admission_reviews.sql
var OwnedAdmissionReviews string

//go:embed 0054_native_warmup_assessments.sql
var NativeWarmUpAssessments string

//go:embed 0055_native_calibration_applicability.sql
var NativeCalibrationApplicability string

//go:embed 0056_source_observation_clock.sql
var SourceObservationClock string

//go:embed 0057_decision_source_membership.sql
var DecisionSourceMembership string

//go:embed 0058_outcome_source_membership.sql
var OutcomeSourceMembership string

//go:embed 0059_decision_review_sources.sql
var DecisionReviewSources string

//go:embed 0060_distinct_evaluation_variants.sql
var DistinctEvaluationVariants string

//go:embed 0061_known_source_leakage_assessments.sql
var KnownSourceLeakageAssessments string

//go:embed 0062_assessment_failure_bindings.sql
var AssessmentFailureBindings string

//go:embed 0063_execution_safety_bindings.sql
var ExecutionSafetyBindings string

//go:embed 0064_admission_safety_bindings.sql
var AdmissionSafetyBindings string

//go:embed 0065_owned_proposal_model_expiry.sql
var OwnedProposalModelExpiry string

//go:embed 0066_owned_excluded_assessment_failure.sql
var OwnedExcludedAssessmentFailure string

//go:embed 0067_social_research_requests.sql
var SocialResearchRequests string

//go:embed 0068_social_research_source_applicability.sql
var SocialResearchSourceApplicability string

//go:embed 0069_retained_social_research_selection.sql
var RetainedSocialResearchSelection string

//go:embed 0070_retained_copy_research_selection.sql
var RetainedCopyResearchSelection string

//go:embed 0071_corporate_action_source_custody.sql
var CorporateActionSourceCustody string

//go:embed 0072_evaluation_corporate_source_cuts.sql
var EvaluationCorporateSourceCuts string

//go:embed 0073_journal_corporate_sources.sql
var JournalCorporateSources string

//go:embed 0074_predeclared_corporate_selection.sql
var PredeclaredCorporateSelection string

//go:embed 0075_observed_portfolio_assessments.sql
var ObservedPortfolioAssessments string

//go:embed 0076_predeclared_holdout_assessments.sql
var PredeclaredHoldoutAssessments string

//go:embed 0077_observed_benchmark_assessments.sql
var ObservedBenchmarkAssessments string

//go:embed 0078_social_research_dispatch.sql
var SocialResearchDispatch string

//go:embed 0079_social_research_worker_health.sql
var SocialResearchWorkerHealth string

//go:embed 0080_native_feature_causality.sql
var NativeFeatureCausality string

//go:embed 0081_disjoint_sample_design.sql
var DisjointSampleDesign string

//go:embed 0082_search_history_multiplicity.sql
var SearchHistoryMultiplicity string

//go:embed 0083_corporate_reference_sources.sql
var CorporateReferenceSources string

//go:embed 0084_corporate_coverage_assessments.sql
var CorporateCoverageAssessments string

//go:embed 0085_total_return_benchmarks.sql
var TotalReturnBenchmarks string

//go:embed 0086_threshold_sensitivity.sql
var ThresholdSensitivity string

//go:embed 0087_holdout_sign_tests.sql
var HoldoutSignTests string

//go:embed 0088_owned_paper_eligibility.sql
var OwnedPaperEligibility string

//go:embed 0089_drawdown_gate.sql
var DrawdownGate string

//go:embed 0090_paper_entry_execution.sql
var PaperEntryExecution string

//go:embed 0091_execution_cost_ledgers.sql
var ExecutionCostLedgers string

//go:embed 0092_shared_entry_liquidity.sql
var SharedEntryLiquidity string

//go:embed 0093_owned_allocation_archive.sql
var OwnedAllocationArchive string

//go:embed 0094_compact_settled_reservations.sql
var CompactSettledReservations string

//go:embed 0095_paper_protective_exits.sql
var PaperProtectiveExits string

//go:embed 0096_paper_execution_worker_health.sql
var PaperExecutionWorkerHealth string

//go:embed 0097_paper_replacement_exits.sql
var PaperReplacementExits string

//go:embed 0098_paper_decision_worker_health.sql
var PaperDecisionWorkerHealth string

//go:embed 0099_paper_basis_windows.sql
var PaperBasisWindows string

//go:embed 0100_feed_archive_custody.sql
var FeedArchiveCustody string

//go:embed 0101_feed_archive_source_index.sql
var FeedArchiveSourceIndex string

//go:embed 0102_feed_archive_prefixes.sql
var FeedArchivePrefixes string

//go:embed 0103_paper_feed_checkpoints.sql
var PaperFeedCheckpoints string

//go:embed 0104_feed_retention.sql
var FeedRetention string

//go:embed 0105_paper_record_archives.sql
var PaperRecordArchives string

//go:embed 0106_paper_owner_intervals.sql
var PaperOwnerIntervals string

//go:embed 0107_paper_record_scopes.sql
var PaperRecordScopes string

//go:embed 0108_paper_sample_order.sql
var PaperSampleOrder string

//go:embed 0109_indexed_allocation_archives.sql
var IndexedAllocationArchives string

//go:embed 0110_paper_history_pages.sql
var PaperHistoryPages string

//go:embed 0111_allocation_financial_references.sql
var AllocationFinancialReferences string

//go:embed 0112_paper_record_retirement.sql
var PaperRecordRetirement string

//go:embed 0113_paper_retention_worker_health.sql
var PaperRetentionWorkerHealth string

//go:embed 0114_decision_review_retirement.sql
var DecisionReviewRetirement string

//go:embed 0115_retired_review_source_groups.sql
var RetiredReviewSourceGroups string

//go:embed 0116_daily_bars.sql
var DailyBars string

// StrategyTrials records daily-engine attempts and append-only returns.
//
//go:embed 0117_strategy_trials.sql
var StrategyTrials string

//go:embed 0118_kalshi_data.sql
var KalshiData string

//go:embed 0119_kalshi_weather.sql
var KalshiWeather string

//go:embed 0120_option_data.sql
var OptionData string

// CappedBooks retains local paper funding, reservations and owned fill events.
//
//go:embed 0121_capped_books.sql
var CappedBooks string

// StrategyGates freezes backtest declarations and final decisions.
//
//go:embed 0122_strategy_gates.sql
var StrategyGates string

// ResearchDeskEvents retains bounded research sessions without trading authority.
//
//go:embed 0123_research_desk_events.sql
var ResearchDeskEvents string

// ForwardDeclarations freezes prospective windows for canonical strategies.
//
//go:embed 0124_forward_declarations.sql
var ForwardDeclarations string

// StrategyTrialBatches fences retained replies until all attempts are registered.
//
//go:embed 0125_strategy_trial_batches.sql
var StrategyTrialBatches string

// CappedBookHistory retains immutable commands behind bounded risk replay heads.
//
//go:embed 0126_capped_book_history.sql
var CappedBookHistory string

// ForwardAssessmentPlans freezes pre-window purged holdout policies.
//
//go:embed 0127_forward_assessment_plans.sql
var ForwardAssessmentPlans string

// StrategyTrialDiagnostics retains completed-run diagnostics with outcomes.
//
//go:embed 0128_strategy_trial_diagnostics.sql
var StrategyTrialDiagnostics string

// CashRates retains dated cash-rate responses and the rates parsed from them.
//
//go:embed 0129_cash_rates.sql
var CashRates string

// ProgrammeRuns records the single run of each registered programme hypothesis.
//
//go:embed 0130_programme_runs.sql
var ProgrammeRuns string

// TiingoDaily retains Tiingo end-of-day responses and their raw rows.
//
//go:embed 0131_tiingo_daily.sql
var TiingoDaily string

// RTDSMVintages retains Philadelphia Fed RTDSM monthly-vintage workbooks and
// their values.
//
//go:embed 0132_rtdsm_vintages.sql
var RTDSMVintages string

// CashRateBoardSeries admits the Board's dotted H.15 series identifiers and
// its whole-release file as cash-rate responses.
//
//go:embed 0133_cash_rate_board_series.sql
var CashRateBoardSeries string

// SocialArchive holds rotated social journal entries and finished research
// dispatches.
//
//go:embed 0134_social_archive.sql
var SocialArchive string

// MarketScans records one ranked market scan per trading session.
//
//go:embed 0135_market_scans.sql
var MarketScans string

// TheorySets records the theories each investigation proposed.
//
//go:embed 0136_theory_sets.sql
var TheorySets string

// TheoryChecks records the quick history check of each kept theory.
//
//go:embed 0137_theory_checks.sql
var TheoryChecks string

// SECMarketArchive lets the social archive table also hold finished SEC
// insider-filing cases.
//
//go:embed 0138_sec_market_archive.sql
var SECMarketArchive string

// ForwardTrials records forward-trial admission runs and admitted trials.
//
//go:embed 0139_forward_trials.sql
var ForwardTrials string

// ForwardTrialOutcomes records each forward trial's concluded assessment.
//
//go:embed 0140_forward_trial_outcomes.sql
var ForwardTrialOutcomes string

// KalshiEvents records Kalshi event observations with their fee terms.
//
//go:embed 0141_kalshi_events.sql
var KalshiEvents string

// KalshiTrades records Kalshi public trade prints, keyed by trade ID.
//
//go:embed 0142_kalshi_trades.sql
var KalshiTrades string

// KalshiResults records the official result of any Kalshi market and the
// markets whose result Mantik waits for.
//
//go:embed 0143_kalshi_results.sql
var KalshiResults string

// KalshiPaperBooks stores Kalshi paper books, their sleeves and the
// append-only command log replayed through the notional book.
//
//go:embed 0144_kalshi_paper_books.sql
var KalshiPaperBooks string

// KalshiHistoryChecks counts Kalshi history-check runs and keeps their
// records, append-only.
//
//go:embed 0145_kalshi_history_checks.sql
var KalshiHistoryChecks string

// KalshiOpportunities logs every Kalshi arbitrage opportunity a recipe saw.
//
//go:embed 0146_kalshi_opportunities.sql
var KalshiOpportunities string

// KalshiForwardTrials records Kalshi forward-trial declarations, one per
// recipe identity, counted in the forward programme with the stock trials.
//
//go:embed 0147_kalshi_forward_trials.sql
var KalshiForwardTrials string

// KalshiTrialOutcomes records Kalshi trial outcomes, the daily reviews of
// promoted Kalshi sleeves and the dates the cycle ran, append-only.
//
//go:embed 0148_kalshi_trial_outcomes.sql
var KalshiTrialOutcomes string

// KalshiClaims records the weekly jobless-claims source fetches and values
// and the claims worker's pre-close forecasts, append-only.
//
//go:embed 0149_kalshi_claims.sql
var KalshiClaims string

// KalshiForecastBenchmarks attaches point-in-time prices to forecasts.
//
//go:embed 0150_kalshi_forecast_benchmarks.sql
var KalshiForecastBenchmarks string

// PositionReviews retains immutable paper position decisions and reviews.
//
//go:embed 0151_position_reviews.sql
var PositionReviews string

// PortfolioReservations retains one append-only capital claim history per
// explicitly bound paper portfolio.
//
//go:embed 0152_portfolio_reservations.sql
var PortfolioReservations string

// PortfolioReviews retains source receipts and completed comparisons.
//
//go:embed 0153_portfolio_reviews.sql
var PortfolioReviews string

// SharedPaperBooks permits one explicitly bounded logical paper-book slice.
//
//go:embed 0154_shared_paper_books.sql
var SharedPaperBooks string
