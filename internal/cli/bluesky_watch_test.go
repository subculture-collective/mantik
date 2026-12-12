package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"

	"git.subcult.tv/subculture-collective/mantik/internal/bluesky"
	"git.subcult.tv/subculture-collective/mantik/internal/socialwatch"
)

const (
	followedDID = "did:plc:aaaaaaaaaaaaaaaaaaaaaaaa"
	newDID      = "did:plc:bbbbbbbbbbbbbbbbbbbbbbbb"
)

// testProfiles finds handles by name.
type testProfiles map[string]string

func (p testProfiles) GetProfile(_ context.Context, actor string) (bluesky.ProfileResult, error) {
	for handle, did := range p {
		if actor == handle || actor == did {
			return bluesky.ProfileResult{Profile: bluesky.Profile{DID: did, Handle: handle}}, nil
		}
	}
	return bluesky.ProfileResult{}, errors.New("nobody has that name")
}

func TestSaveBlueskyWatch(t *testing.T) {
	policy := socialwatch.Policy{ID: "watch-some-one", Provider: "bluesky", AccountID: followedDID, Symbols: []string{"AAPL", "SPY"}, Behavior: "research", MaxObservationDelaySeconds: 3600, Enabled: true}
	catalog := socialwatch.Catalog{ReceiverID: "receiver-1", Watches: []socialwatch.WatchView{{Policy: socialwatch.PolicyRecord{Command: socialwatch.PolicyCommand{Policy: policy}, SHA256: "previous"}}}}
	profiles := testProfiles{"some.one.example": followedDID, "Some-One.bsky.social": newDID}
	yes, no := true, false
	for name, c := range map[string]struct {
		edit    blueskyEdit
		want    socialwatch.PolicyCommand // ID is random
		message string
		err     string
	}{
		"a new account": {
			edit:    blueskyEdit{Account: "https://bsky.app/profile/Some-One.bsky.social", Symbols: []string{"QQQ"}},
			want:    socialwatch.PolicyCommand{ReceiverID: "receiver-1", Policy: socialwatch.Policy{ID: "watch-some-one-2", Provider: "bluesky", AccountID: newDID, Symbols: []string{"QQQ"}, Behavior: "research", MaxObservationDelaySeconds: blueskyWatchDelay, Enabled: true}},
			message: "Following Some-One.bsky.social for posts about QQQ.",
		},
		"other stocks": {
			edit:    blueskyEdit{Account: "@some.one.example", Symbols: []string{"QQQ"}},
			want:    socialwatch.PolicyCommand{ReceiverID: "receiver-1", PreviousSHA256: "previous", Policy: socialwatch.Policy{ID: "watch-some-one", Provider: "bluesky", AccountID: followedDID, Symbols: []string{"QQQ"}, Behavior: "research", MaxObservationDelaySeconds: 3600, Enabled: true}},
			message: "Updated some.one.example for posts about QQQ.",
		},
		"a pause keeps the stocks": {
			edit:    blueskyEdit{Account: followedDID, Enabled: &no},
			want:    socialwatch.PolicyCommand{ReceiverID: "receiver-1", PreviousSHA256: "previous", Policy: socialwatch.Policy{ID: "watch-some-one", Provider: "bluesky", AccountID: followedDID, Symbols: []string{"AAPL", "SPY"}, Behavior: "research", MaxObservationDelaySeconds: 3600}},
			message: "Paused some.one.example",
		},
		"no change":            {edit: blueskyEdit{Account: "some.one.example", Symbols: []string{"AAPL", "SPY"}, Enabled: &yes}, message: "No change"},
		"a new account paused": {edit: blueskyEdit{Account: newDID, Enabled: &no}, err: "is not followed"},
		"a new account looks for any stock": {
			edit:    blueskyEdit{Account: newDID},
			want:    socialwatch.PolicyCommand{ReceiverID: "receiver-1", Policy: socialwatch.Policy{ID: "watch-some-one-2", Provider: "bluesky", AccountID: newDID, Symbols: []string{}, AnyStock: true, Behavior: "research", MaxObservationDelaySeconds: blueskyWatchDelay, Enabled: true}},
			message: "Following Some-One.bsky.social for posts about any stock.",
		},
		"any stock": {
			edit:    blueskyEdit{Account: followedDID, AnyStock: true},
			want:    socialwatch.PolicyCommand{ReceiverID: "receiver-1", PreviousSHA256: "previous", Policy: socialwatch.Policy{ID: "watch-some-one", Provider: "bluesky", AccountID: followedDID, Symbols: []string{}, AnyStock: true, Behavior: "research", MaxObservationDelaySeconds: 3600, Enabled: true}},
			message: "Updated some.one.example for posts about any stock.",
		},
		"both":               {edit: blueskyEdit{Account: followedDID, Symbols: []string{"SPY"}, AnyStock: true}, err: "not both"},
		"an unknown account": {edit: blueskyEdit{Account: "nobody.example", Symbols: []string{"SPY"}}, err: "cannot find nobody.example"},
		"not an account":     {edit: blueskyEdit{Account: "two words", Symbols: []string{"SPY"}}, err: "Bluesky handle"},
	} {
		t.Run(name, func(t *testing.T) {
			var sent []socialwatch.PolicyCommand
			base := tuiService(t, map[string]any{"/v1/social-history": catalog, "/v1/social-watches": http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var v socialwatch.PolicyCommand
				if err := json.NewDecoder(r.Body).Decode(&v); err != nil || r.Method != http.MethodPost {
					t.Error(r.Method, err)
				}
				sent = append(sent, v)
				_, _ = w.Write([]byte("{}"))
			})})
			var out bytes.Buffer
			err := saveBlueskyWatch(t.Context(), base, profiles, c.edit, &out)
			if c.err != "" {
				if err == nil || !strings.Contains(err.Error(), c.err) || len(sent) > 0 {
					t.Fatal(err, sent)
				}
				return
			}
			if err != nil || !strings.Contains(out.String(), c.message) {
				t.Fatal(err, out.String())
			}
			if c.want.ReceiverID == "" {
				if len(sent) != 0 {
					t.Fatal(sent)
				}
				return
			}
			if len(sent) != 1 || !strings.HasPrefix(sent[0].ID, "policy-") {
				t.Fatal(sent)
			}
			sent[0].ID = ""
			got, _ := json.Marshal(sent[0])
			want, _ := json.Marshal(c.want)
			if !bytes.Equal(got, want) {
				t.Fatalf("sent %s\nwant %s", got, want)
			}
		})
	}
}

func TestParseSymbols(t *testing.T) {
	got, err := parseSymbols(" $spy, aapl;BRK.B spy")
	if err != nil || !slices.Equal(got, []string{"AAPL", "BRK.B", "SPY"}) {
		t.Fatal(got, err)
	}
	for _, text := range []string{"AAPL, no/slash", "A B C D E F G H I J K L M N O P Q"} {
		if _, err := parseSymbols(text); err == nil {
			t.Error("accepted", text)
		}
	}
}

func TestBlueskyActor(t *testing.T) {
	for in, want := range map[string]string{"@name.example": "name.example", "name": "name.bsky.social", " https://bsky.app/profile/name.example/post/3abc ": "name.example", followedDID: followedDID, "": ""} {
		if got := blueskyActor(in); got != want {
			t.Errorf("%q: %q", in, got)
		}
	}
}
