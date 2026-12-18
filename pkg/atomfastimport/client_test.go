package atomfastimport

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestAtomCloudPublicAPI(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(out http.ResponseWriter, request *http.Request) {
		out.Header().Set("Content-Type", "application/json")
		switch request.URL.RequestURI() {
		case "/api/v2/catalog/tracks?sort=uploaded&offset=0&limit=1":
			fmt.Fprint(out, `{"total":2,"items":[{"id":42,"author":{"name":"Author","username":"author"}}]}`)
		case "/api/v2/catalog/tracks?sort=uploaded&offset=1&limit=1":
			fmt.Fprint(out, `{"total":2,"items":[{"id":41,"author":null}]}`)
		case "/api/v2/catalog/tracks?sort=uploaded&offset=2&limit=1":
			fmt.Fprint(out, `{"total":2,"items":[]}`)
		case "/api/v2/tracks/42":
			fmt.Fprint(out, `{"id":42,"devices":["AtomSwift","AtomFast"]}`)
		case "/api/v2/tracks/42/points":
			fmt.Fprint(out, `{"t":[1734048000007,1734048002010,1734048004010],"dose":[0.0358,null,0],"lat":[50,50.01,50.02],"lng":[12,12.01,12.02],"cps":[2.5,4,null],"alt":[100.5,101,0],"acc":[3.5,0,null],"temp":[18,20,null],"speed":[12.6,15,0],"dv":[2,6,3],"sm":[2,1,0],"sens":[2250,300,7350],"err":[11.547,20,null],"mag":[null,200,74787.125],"magAcc":[null,1,0]}`)
		default:
			http.NotFound(out, request)
		}
	}))
	defer server.Close()
	client := NewClient(Config{BaseURL: server.URL, PageLimit: 1})
	ctx := t.Context()
	for index, want := range []RecentTrack{{ID: "42", Author: "Author"}, {ID: "41"}} {
		tracks, err := client.FetchRecentTracks(ctx, index+1)
		if err != nil || len(tracks) != 1 || tracks[0] != want {
			t.Fatalf("page %d = %+v, %v", index+1, tracks, err)
		}
	}
	tracks, err := client.FetchRecentTracks(ctx, 3)
	if err != nil || len(tracks) != 0 {
		t.Fatalf("last page = %+v, %v", tracks, err)
	}
	track, err := client.FetchTrackPayload(ctx, "42")
	if err != nil {
		t.Fatal(err)
	}
	if track.DeviceName != "AtomSwift, AtomFast" || len(track.Markers) != 2 {
		t.Fatalf("track device or marker count wrong: %+v", track)
	}
	first, last := track.Markers[0], track.Markers[1]
	if first.DoseRate != 0.0358 || first.CountRate != 2.5 || first.Date != 1734048000 ||
		*first.Original.TimestampMillis != 1734048000007 || *first.Original.HorizontalError != 3.5 ||
		*first.Original.Temperature != 18 || first.Detector != "AtomSwift" || *first.Original.Speed != 12.6 {
		t.Fatalf("first marker = %+v, original = %+v", first, first.Original)
	}
	if last.Lat != 50.02 || last.DoseRate != 0 || !last.DoseRateValid || last.Detector != "AtomFast" || *last.Original.Speed != 0 ||
		last.Original.CountRate != nil || last.Original.Altitude == nil || *last.Original.Altitude != 0 {
		t.Fatalf("optional values shifted or replaced: %+v, original = %+v", last, last.Original)
	}
	firstInstrument, lastInstrument := first.Original.AtomCloud, last.Original.AtomCloud
	if firstInstrument == nil || firstInstrument.DeviceModel != "AtomSwift" || *firstInstrument.DeviceCode != 2 ||
		*firstInstrument.SearchMode != 2 || *firstInstrument.Sensitivity != 2250 || *firstInstrument.SearchErrorPercent != 11.547 {
		t.Fatalf("first instrument telemetry = %+v", firstInstrument)
	}
	if lastInstrument == nil || lastInstrument.DeviceModel != "AtomFast" || *lastInstrument.DeviceCode != 3 ||
		*lastInstrument.SearchMode != 0 || *lastInstrument.Sensitivity != 7350 || lastInstrument.SearchErrorPercent != nil ||
		*lastInstrument.MagneticField != 74787.125 || *lastInstrument.MagneticAccuracyCode != 0 {
		t.Fatalf("last instrument telemetry = %+v", lastInstrument)
	}
}

func TestAtomCloudDetectorWithoutCatalogModel(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(out http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/api/v2/tracks/78":
			fmt.Fprint(out, `{"id":78,"devices":["before {","Unknown"]}`)
		case "/api/v2/tracks/78/points":
			fmt.Fprint(out, `{"t":[1734048000007,1734048002010],"dose":[0.0358,0.04],"lat":[50,50.01],"lng":[12,12.01],"dv":[0,2]}`)
		default:
			http.NotFound(out, request)
		}
	}))
	defer server.Close()
	client := NewClient(Config{BaseURL: server.URL})
	track, err := client.FetchTrackPayload(t.Context(), "78")
	if err != nil || len(track.Markers) != 2 || track.DeviceName != "Unknown" {
		t.Fatalf("unexpected payload: %+v, %v", track, err)
	}
	if unknown := track.Markers[0]; unknown.DeviceName != "Unknown" || unknown.Detector != "" ||
		unknown.Original.AtomCloud.DeviceCode == nil || *unknown.Original.AtomCloud.DeviceCode != 0 {
		t.Fatalf("unknown code became a detector: %+v", unknown)
	}
	if swift := track.Markers[1]; swift.DeviceName != "AtomSwift" || swift.Detector != "AtomSwift" {
		t.Fatalf("known code did not supply the model: %+v", swift)
	}
}

func TestAtomCloudRejectsHTMLAndMisalignedColumns(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(out http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/api/v2/catalog/tracks":
			fmt.Fprint(out, `<!DOCTYPE html><title>AtomCloud</title>`)
		case "/api/v2/tracks/42":
			fmt.Fprint(out, `{"id":42}`)
		case "/api/v2/tracks/42/points":
			fmt.Fprint(out, `{"t":[1734048000007],"lat":[50],"lng":[12],"dose":[]}`)
		default:
			http.NotFound(out, request)
		}
	}))
	defer server.Close()
	client := NewClient(Config{BaseURL: server.URL})
	if _, err := client.FetchRecentTracks(t.Context(), 1); err == nil {
		t.Fatal("accepted HTML as a page of tracks")
	}
	if _, err := client.FetchTrackPayload(t.Context(), "42"); err == nil {
		t.Fatal("accepted misaligned point columns")
	}
}
