package main

import (
	"context"
	"errors"
	"fmt"
	"math"
)

const (
	ResultWin  = "win"
	ResultLoss = "loss"
	ResultDraw = "draw"
)

type Match struct {
	Result  string `json:"result"`
	Kills   int    `json:"kills"`
	Deaths  int    `json:"deaths"`
	Assists int    `json:"assists"`
}

type Report struct {
	MatchCount     int     `json:"match_count"`
	Wins           int     `json:"wins"`
	Losses         int     `json:"losses"`
	Draws          int     `json:"draws"`
	TotalKills     int     `json:"total_kills"`
	TotalDeaths    int     `json:"total_deaths"`
	TotalAssists   int     `json:"total_assists"`
	WinRate        float64 `json:"win_rate"`
	AverageKills   float64 `json:"average_kills"`
	AverageDeaths  float64 `json:"average_deaths"`
	AverageAssists float64 `json:"average_assists"`
}

func validateMatches(matches []Match) error {
	return validateMatchesContext(context.Background(), matches)
}

func validateMatchesContext(ctx context.Context, matches []Match) error {
	if len(matches) == 0 {
		return errors.New("session must contain at least one match")
	}
	for i, match := range matches {
		if err := ctx.Err(); err != nil {
			return err
		}
		if match.Result != ResultWin && match.Result != ResultLoss && match.Result != ResultDraw {
			return fmt.Errorf("match %d: result must be win, loss or draw", i+1)
		}
		if match.Kills < 0 || match.Deaths < 0 || match.Assists < 0 {
			return fmt.Errorf("match %d: kills, deaths and assists cannot be negative", i+1)
		}
	}
	return nil
}

func AnalyzeMatches(matches []Match) (Report, error) {
	return analyzeMatches(context.Background(), matches)
}

func analyzeMatches(ctx context.Context, matches []Match) (Report, error) {
	err := validateMatchesContext(ctx, matches)
	if err != nil {
		return Report{}, err
	}

	report := Report{MatchCount: len(matches)}
	for i, match := range matches {
		if err := ctx.Err(); err != nil {
			return Report{}, err
		}
		// Проверяем сумму до сложения, чтобы int не переполнился.
		if match.Kills > math.MaxInt-report.TotalKills {
			return Report{}, fmt.Errorf("match %d: total kills exceed int range", i+1)
		}
		if match.Deaths > math.MaxInt-report.TotalDeaths {
			return Report{}, fmt.Errorf("match %d: total deaths exceed int range", i+1)
		}
		if match.Assists > math.MaxInt-report.TotalAssists {
			return Report{}, fmt.Errorf("match %d: total assists exceed int range", i+1)
		}
		report.TotalKills += match.Kills
		report.TotalDeaths += match.Deaths
		report.TotalAssists += match.Assists

		switch match.Result {
		case ResultWin:
			report.Wins++
		case ResultLoss:
			report.Losses++
		case ResultDraw:
			report.Draws++
		}
	}

	count := float64(report.MatchCount)
	report.WinRate = float64(report.Wins) / count * 100
	report.AverageKills = float64(report.TotalKills) / count
	report.AverageDeaths = float64(report.TotalDeaths) / count
	report.AverageAssists = float64(report.TotalAssists) / count
	return report, nil
}
