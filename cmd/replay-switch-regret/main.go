package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"weave-os/router/internal/routingpolicy"
)

func parseHorizons(list string) ([]int, error) {
	var horizons []int
	for part := range strings.SplitSeq(list, ",") {
		turns, err := strconv.Atoi(strings.TrimSpace(part))
		if err != nil || turns < 1 {
			return nil, fmt.Errorf("horizon %q must be a positive number of turns", part)
		}
		horizons = append(horizons, turns)
	}
	return horizons, nil
}

func replayedRules(downgradeHorizons []int, upgradeHorizon int) []namedRule {
	rules := []namedRule{
		{name: "cost_gate_selection"},
		{name: "follow_pick", rule: func(input routingpolicy.SwitchInput) routingpolicy.SwitchVerdict {
			return routingpolicy.SwitchVerdict{Serve: input.Fresh}
		}},
	}
	for _, turns := range downgradeHorizons {
		horizons := routingpolicy.SwitchHorizons{DowngradeTurns: turns, UpgradeTurns: upgradeHorizon}
		rules = append(rules, namedRule{name: fmt.Sprintf("horizon_%d_%d", turns, upgradeHorizon), rule: horizons.Decide})
	}
	return rules
}

func run(args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("replay-switch-regret", flag.ContinueOnError)
	flags.SetOutput(stderr)
	inputPath := flags.String("input", "", "JSONL router logs containing router.switch_shadow lines (required)")
	downgradeList := flags.String("downgrade-horizons", "3,10,25", "Comma-separated DecideSwitch downgrade horizons to compare, in turns")
	upgradeHorizon := flags.Int("upgrade-horizon", routingpolicy.DefaultSwitchHorizons.UpgradeTurns, "DecideSwitch upgrade horizon, in turns")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if *inputPath == "" || flags.NArg() != 0 {
		return errors.New("use -input PATH with no positional arguments")
	}
	downgradeHorizons, err := parseHorizons(*downgradeList)
	if err != nil {
		return err
	}
	if *upgradeHorizon < 1 {
		return errors.New("upgrade horizon must be a positive number of turns")
	}
	input, err := os.Open(*inputPath)
	if err != nil {
		return fmt.Errorf("open switch shadow log: %w", err)
	}
	defer func() { _ = input.Close() }()
	log, err := readShadowLog(input)
	if err != nil {
		return err
	}
	output, err := replay(log, replayedRules(downgradeHorizons, *upgradeHorizon))
	if err != nil {
		return err
	}
	encoder := json.NewEncoder(stdout)
	encoder.SetIndent("", "  ")
	return encoder.Encode(output)
}

func main() {
	if err := run(os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
