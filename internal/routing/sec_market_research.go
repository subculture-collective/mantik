package routing

import (
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/domain"
	"git.subcult.tv/subculture-collective/mantik/internal/workerplan"
)

// OwnedSECMarketSource owns research cases opened by the market-wide SEC
// insider intake. Like social research, its cases only ask for research.
const OwnedSECMarketSource = "owned-sec-market-research"

// SECMarketMaxAgeSeconds is how long after EDGAR accepted a filing it can
// still open a case. An older filing is no longer news.
const SECMarketMaxAgeSeconds = 86400

// ownedResearch reports whether a case owner is a service-owned research
// source. Those sources bound their own cases, so they do not use up the
// operator's trigger and case limits.
func ownedResearch(owner string) bool {
	return owner == OwnedSocialResearchSource || owner == OwnedSECMarketSource
}

// DispatchSECMarketResearch is called by the source owner within its
// transaction. It opens one research case for one insider-purchase signal;
// the only resulting behavior is research.
func DispatchSECMarketResearch(s *domain.RoutingState, i domain.RoutingInput, signalSHA string) (*domain.RoutingState, domain.TriggerDefinition, domain.RoutingReceipt, error) {
	if i.Source != OwnedSECMarketSource || i.Kind != "event" || i.EventName != "sec_insider_purchase" || i.EvidenceClass != "recorded_market_unqualified" || !digestPattern.MatchString(signalSHA) || ValidateInput(i) != nil {
		return s, domain.TriggerDefinition{}, domain.RoutingReceipt{}, ErrInvalid
	}
	id := "sec-market-owned-" + workerplan.Digest([]byte(signalSHA + "/" + i.Symbol))[:48]
	d := domain.TriggerDefinition{ID: id, Owner: OwnedSECMarketSource, CaseKey: id, Behavior: "research", Condition: domain.Condition{Kind: "event", EventName: i.EventName}, ValidFrom: i.ReceivedAt, ValidUntil: i.ReceivedAt.Add(time.Second), RepeatPolicy: "once", Requirements: domain.SourceRequirements{Source: i.Source, Symbol: i.Symbol, EvidenceClass: i.EvidenceClass, MaxAgeSeconds: SECMarketMaxAgeSeconds}}
	next, err := register(s, d, true)
	if err != nil {
		return s, d, domain.RoutingReceipt{}, err
	}
	next, receipt, err := Apply(next, i)
	if err != nil {
		return s, d, receipt, err
	}
	if len(receipt.Matches) != 1 || receipt.Matches[0].DefinitionID != id || receipt.Matches[0].Transition != "opened" || receipt.Duplicate {
		return s, d, receipt, ErrConflict
	}
	return next, d, receipt, nil
}
