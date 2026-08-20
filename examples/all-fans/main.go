package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"slices"
	"strings"
	"time"

	"github.com/deorth-kku/go-lmsensors"
)

func main() {
	log := slog.Default()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, os.Kill)
	defer stop()

	if err := lmsensors.Init(); err != nil {
		panic(err)
	}

	for {
		system, err := lmsensors.Get()
		if err != nil {
			log.Error("Can't get sensor readings", "err", err)
			os.Exit(1)
		}

		var ss []string

		var chipIDs []string
		for _, chip := range system.Chips {
			chipIDs = append(chipIDs, chip.ID)
		}
		slices.Sort(chipIDs)

		for _, chipID := range chipIDs {
			chip := system.Chips[chipID]

			var sensorNames []string
			for _, sensor := range chip.Sensors {
				sensorNames = append(sensorNames, sensor.GetName())
			}
			slices.Sort(sensorNames)

			for _, s := range sensorNames {
				reading := chip.Sensors[s]

				if fan, ok := reading.(*lmsensors.FanSensor); ok && fan.Value != 0.0 {
					ss = append(ss, fan.String())
				}
			}
		}

		fmt.Println(strings.Join(ss, "\t"))

		select {
		case <-ctx.Done():
			return
		case <-time.After(1 * time.Second):
			continue
		}
	}
}
