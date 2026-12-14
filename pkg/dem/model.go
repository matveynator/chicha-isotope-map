package dem

import (
	"fmt"
	"strings"
)

type Model string

const (
	SRTM90       Model = "srtm90"
	SRTM30       Model = "srtm30"
	Copernicus30 Model = "copernicus30"
	ASTER30      Model = "aster30"
	DefaultModel       = SRTM90
)

const Help = "Digital elevation model (DEM). Estimated disk space for the complete source:\n" +
	"  srtm90        SRTM 90 m (default; ~12-20 GB ZIP and ~40.5 GB optional raw HGT)\n" +
	"  srtm30        SRTM GL1 30 m (~70-380 GB)\n" +
	"  copernicus30  Copernicus GLO-30 public (~600 GB)\n" +
	"  aster30       ASTER GDEM 30 m (~320-380 GB; NASA Earthdata token required)"

func ParseModel(name string) (Model, error) {
	switch Model(strings.ToLower(strings.TrimSpace(name))) {
	case SRTM90, SRTM30, Copernicus30, ASTER30:
		return Model(strings.ToLower(strings.TrimSpace(name))), nil
	default:
		return "", fmt.Errorf("unknown DEM model %q: choose srtm90, srtm30, copernicus30 or aster30", name)
	}
}

func (model Model) Dataset() string { return string(model) + "m" }

func (model Model) Resolution() string {
	if model == SRTM90 {
		return "3 arc-seconds"
	}
	if model == Copernicus30 {
		return "1 arc-second latitude; longitude varies"
	}
	return "1 arc-second"
}

func (model Model) Datum() string {
	if model == Copernicus30 {
		return "EGM2008"
	}
	return "EGM96"
}

func (model Model) side() int {
	if model == SRTM90 {
		return 1201
	}
	return 3601
}

func (model Model) covers(latitude float64) bool {
	switch model {
	case SRTM90, SRTM30:
		return latitude >= -56 && latitude < 60
	case ASTER30:
		return latitude >= -83 && latitude < 83
	default:
		return latitude >= -90 && latitude <= 90
	}
}

func tileFilename(name string, model Model) string {
	switch model {
	case SRTM90:
		return name + ".hgt.zip"
	default:
		return name + ".tif"
	}
}
