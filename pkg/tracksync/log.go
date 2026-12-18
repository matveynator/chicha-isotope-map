package tracksync

import (
	"fmt"
	"io"
	"strings"

	"github.com/matveynator/chicha-isotope-map/pkg/database"
	"github.com/matveynator/chicha-isotope-map/pkg/enrichment"
	"github.com/matveynator/chicha-isotope-map/pkg/environment"
)

func FormatHeightChanges(changes environment.HeightChanges) string {
	var parts []string
	if added := changes.Added; added.Count != 0 {
		parts = append(parts, fmt.Sprintf("добавлено %d (%s)", added.Count, formatHeightRange(added)))
	}
	if corrected := changes.Corrected; corrected.Count != 0 {
		parts = append(parts, fmt.Sprintf("скорректировано %d (было %s, стало %s)",
			corrected.Count, formatHeightRange(changes.Previous), formatHeightRange(corrected)))
	}
	if removed := changes.Removed; removed.Count != 0 {
		parts = append(parts, fmt.Sprintf("нет данных у %d (было %s)", removed.Count, formatHeightRange(removed)))
	}
	if changes.Unchanged != 0 {
		parts = append(parts, fmt.Sprintf("без изменений %d", changes.Unchanged))
	}
	if changes.Missing != 0 {
		parts = append(parts, fmt.Sprintf("нет данных %d", changes.Missing))
	}
	return strings.Join(parts, ", ")
}

func writeTrackSummary(out io.Writer, track string, completed, total int64, result enrichment.RefreshResult, terrain enrichment.TerrainChanges, partial bool) error {
	var parts []string
	if terrain.Points != 0 {
		parts = append(parts, fmt.Sprintf("точек %d, из них с исходной высотой %d", terrain.Points, terrain.Measured))
		parts = append(parts, "рельеф DEM: "+FormatHeightChanges(terrain.Ground))
		if terrain.Clearance.Missing != terrain.Points || result.Aircraft == database.AircraftConfirmed {
			parts = append(parts, "просвет над рельефом: "+FormatHeightChanges(terrain.Clearance))
		}
	} else {
		parts = append(parts, "сверка завершена")
	}
	if partial {
		parts = append(parts, "статистика только по точкам после возобновления")
	}
	classification := "не определён"
	switch {
	case result.Spaceflight:
		classification = "космический"
	case result.Aircraft == database.AircraftConfirmed:
		classification = "самолёт"
	case result.Aircraft == database.AircraftGround:
		classification = "наземный"
	}
	parts = append(parts, "тип трека: "+classification)
	_, err := fmt.Fprintf(out, "%d/%d — трек %s: %s.\n", completed, total, track, strings.Join(parts, ". "))
	return err
}

func formatHeightRange(heights environment.HeightRange) string {
	if heights.Min == heights.Max {
		return fmt.Sprintf("%.2f м", heights.Min)
	}
	return fmt.Sprintf("%.2f–%.2f м", heights.Min, heights.Max)
}
