package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"text/tabwriter"
	"time"
)

const budgetURL = "https://ki-utvikling.nav.no/min-side/budsjett"

type budgetSummary struct {
	BudgetAmount   *float64 `json:"budgetAmount"`
	ConsumedAmount *float64 `json:"consumedAmount"`
	RaisesLeft     *int     `json:"raisesLeft"`
}

func cmdBudget(args []string, open bool) error {
	if len(args) > 0 {
		if len(args) == 1 && args[0] == "log" && !open {
			return cmdBudgetLog(time.Now())
		}
		return fmt.Errorf("bruk 'nav-pilot budget [--open]' eller 'nav-pilot budget log'")
	}
	if !open {
		var summary budgetSummary
		err := fetchBudget("/api/v1/budget", &summary)
		if err != nil {
			summary = budgetSummary{}
		}
		left, raisesLeft := "ukjent", "ukjent"
		if summary.BudgetAmount != nil && summary.ConsumedAmount != nil {
			left = budgetUSD(max(0, *summary.BudgetAmount-*summary.ConsumedAmount))
		}
		if summary.RaisesLeft != nil {
			raisesLeft = fmt.Sprint(*summary.RaisesLeft)
		}
		fmt.Printf("Budsjett: %s\nBrukt: %s\nIgjen: %s\nPåfyll igjen denne måneden: %s\n\n", budgetUSDOrUnknown(summary.BudgetAmount), budgetUSDOrUnknown(summary.ConsumedAmount), left, raisesLeft)
		printBudgetFetchReason(err)
		fmt.Println(budgetURL)
		return nil
	}

	fmt.Println("Se budsjettet ditt for Copilot, hva du har brukt denne måneden og påfyll du har fått, på:")
	fmt.Println("  " + budgetURL)
	fmt.Println("Der ber du også om mer når budsjettet er brukt opp.")
	if err := openBrowserFn(budgetURL); err != nil {
		fmt.Println(dim("Fikk ikke åpnet nettleseren. Åpne lenken over selv."))
	}
	return nil
}

func fetchBudget(path string, dst any) error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	token, err := gatewayToken(ctx)
	if err != nil {
		return err
	}
	return gatewayGET(ctx, copilotCLIURL(), path, token, dst)
}

func budgetUSD(amount float64) string {
	return strings.Replace(fmt.Sprintf("%.2f USD", amount), ".", ",", 1)
}

func printBudgetFetchReason(err error) {
	var loginErr gatewayLoginError
	switch {
	case err == nil:
	case errors.As(err, &loginErr):
		fmt.Println(capitalize(loginErr.Error()) + ".")
	case errors.Is(err, errUnreachableNB):
		fmt.Println("Fikk ikke kontakt med copilot-cli. Sjekk at naisdevice er på.")
	default:
		fmt.Println("Fikk ikke hentet budsjettdata.")
	}
}

func budgetUSDOrUnknown(amount *float64) string {
	if amount == nil {
		return "ukjent"
	}
	return budgetUSD(*amount)
}

var budgetCategories = map[string]string{
	"koding": "Koding", "feilsoking": "Feilsøking", "testing": "Testing", "dokumentasjon": "Dokumentasjon",
	"analyse_data": "Analyse av data", "laering": "Læring", "annet": "Annet",
}

var budgetStatuses = map[string]string{
	"applied": "Lagt inn", "pending": "Venter", "failed": "Feilet", "dry_run": "Prøvekjøring", "expired": "Utløpt",
}

func cmdBudgetLog(now time.Time) error {
	var history struct {
		Raises []struct {
			CreatedAt time.Time `json:"createdAt"`
			AmountUSD int       `json:"amountUsd"`
			Category  string    `json:"category"`
			Status    string    `json:"status"`
		} `json:"raises"`
	}
	if err := fetchBudget("/api/v1/budget/raises", &history); err != nil || history.Raises == nil {
		fmt.Println("Påfyllshistorikk: ukjent")
		printBudgetFetchReason(err)
		fmt.Println(budgetURL)
		return nil
	}
	table := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	shown := false
	for _, raise := range history.Raises {
		created := raise.CreatedAt.In(now.Location())
		if created.Year() != now.Year() {
			continue
		}
		if !shown {
			fmt.Fprintln(table, "Tidspunkt\tBeløp\tKategori\tStatus")
			shown = true
		}
		fmt.Fprintf(table, "%s\t+%d USD\t%s\t%s\n", created.Format("02.01.2006 15:04"), raise.AmountUSD,
			cmp.Or(budgetCategories[raise.Category], "Ukjent"), cmp.Or(budgetStatuses[raise.Status], "Ukjent"))
	}
	if !shown {
		fmt.Printf("Ingen påfyll i %d.\n", now.Year())
	}
	return table.Flush()
}
