package recoverydrill

import (
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestUnarmedPointsDoNothing(t *testing.T) {
	t.Setenv(Env, "")
	Exit = func(int) { t.Fatal("unarmed point exited") }
	t.Cleanup(func() { Exit = os.Exit })
	for _, p := range Points {
		Interrupt(p, "buy", "id")
	}
}

func TestArmedPointMatchesPointAndSide(t *testing.T) {
	exited := []string{}
	Exit = func(code int) {
		if code != ExitCode {
			t.Fatal(code)
		}
		exited = append(exited, "exit")
	}
	t.Cleanup(func() { Exit = os.Exit })
	t.Setenv(Env, IntentRetained+":sell")
	Interrupt(IntentRetained, "buy", "entry")
	Interrupt(OrderPosted, "sell", "exit")
	if len(exited) != 0 {
		t.Fatal("wrong point or side fired", exited)
	}
	Interrupt(IntentRetained, "sell", "exit")
	t.Setenv(Env, FillsRead)
	Interrupt(FillsRead, "buy", "fill")
	if len(exited) != 2 {
		t.Fatal("armed point did not fire", exited)
	}
}

func TestUnknownArmingIsRefused(t *testing.T) {
	for _, raw := range []string{"intent", "intent-retained:short", "order-posted:"} {
		t.Setenv(Env, raw)
		if _, _, err := Armed(); err == nil {
			t.Fatal("accepted", raw)
		}
	}
}

// The real exit runs no deferred cleanup and reports the point on stderr.
func TestInterruptExitsTheProcess(t *testing.T) {
	if os.Getenv("MANTIK_RECOVERYDRILL_CHILD") == "1" {
		defer os.Stdout.WriteString("deferred cleanup ran\n")
		Interrupt(OrderPosted, "buy", "sized-child")
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestInterruptExitsTheProcess$")
	cmd.Env = append(os.Environ(), "MANTIK_RECOVERYDRILL_CHILD=1", Env+"="+OrderPosted)
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != ExitCode {
		t.Fatal("child did not exit with the drill code", err, string(out))
	}
	if !strings.Contains(string(out), `{"recovery_interrupt":"order-posted","side":"buy","client_order_id":"sized-child"}`) || strings.Contains(string(out), "deferred cleanup ran") {
		t.Fatal(string(out))
	}
}
