package main

import (
	"fmt"
	"log/slog"

	"github.com/deorth-kku/go-lmsensors"
)

func main() {
	log := slog.Default()

	if err := lmsensors.Init(); err != nil {
		panic(err)
	}

	sensors, err := lmsensors.Get()
	if err != nil {
		log.Error("Can't get sensor readings", "err", err)
	}

	for _, chip := range sensors.Chips {
		fmt.Println(chip.String())
		for _, reading := range chip.Sensors {
			fmt.Println("  " + reading.String())
		}
	}
}
