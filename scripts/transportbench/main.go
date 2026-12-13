// Transportbench compares independently decodable marker records over real TCP sockets.
package main

import (
	"bufio"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"time"

	gorilla "github.com/gorilla/websocket"
	"github.com/matveynator/chicha-isotope-map/pkg/webdelivery"
	legacy "golang.org/x/net/websocket"
)

type measurement struct {
	ID        int     `json:"id"`
	Lat       float64 `json:"lat"`
	Lon       float64 `json:"lon"`
	Height    float64 `json:"ellipsoidHeight"`
	Date      int64   `json:"date"`
	DoseRate  float64 `json:"doseRate"`
	CountRate float64 `json:"countRate"`
	TrackID   string  `json:"trackID"`
	Device    string  `json:"deviceName"`
	Speed     int     `json:"speed"`
}

type packet struct {
	Event  string       `json:"event"`
	Marker *measurement `json:"marker,omitempty"`
}

type meter struct {
	net.Conn
	received int
	reads    int
	stats    chan [2]int
}

func (connection *meter) Read(buffer []byte) (int, error) {
	count, err := connection.Conn.Read(buffer)
	connection.received += count
	connection.reads++
	select {
	case <-connection.stats:
	default:
	}
	connection.stats <- [2]int{connection.received, connection.reads}
	return count, err
}

func main() {
	const total = 4000
	packets := make([]packet, total)
	for index := range packets {
		packets[index] = packet{"marker", &measurement{index, 49.36 + float64(index)/160000, 14.4 + float64(index)/150000,
			1100 + float64(index%241)/3, 1700030000 + int64(index), .1 + float64(index%147)/600, float64(300 + index%239), "flight-2026-01", "Benchmark detector", 160}}
	}
	upgrader := gorilla.Upgrader{EnableCompression: true}
	mux := http.NewServeMux()
	mux.Handle("/legacy", legacy.Handler(func(connection *legacy.Conn) {
		for _, message := range packets {
			if legacy.JSON.Send(connection, message) != nil {
				return
			}
		}
		_ = legacy.JSON.Send(connection, packet{Event: "done"})
	}))
	mux.HandleFunc("/deflate", func(writer http.ResponseWriter, request *http.Request) {
		connection, err := upgrader.Upgrade(writer, request, nil)
		if err != nil {
			return
		}
		defer connection.Close()
		if err := connection.SetCompressionLevel(gzip.BestSpeed); err != nil {
			return
		}
		for _, message := range packets {
			if connection.WriteJSON(message) != nil {
				return
			}
		}
		_ = connection.WriteJSON(packet{Event: "done"})
	})
	mux.HandleFunc("/sse", func(writer http.ResponseWriter, request *http.Request) {
		stream, err := webdelivery.OpenEventStream(writer, request)
		if err != nil || stream == nil {
			return
		}
		defer stream.Stop()
		for _, message := range packets {
			encoded, err := json.Marshal(message.Marker)
			if err != nil || stream.SendMarker(encoded) != nil {
				return
			}
		}
		if stream.Send("done", "end") == nil {
			_ = stream.Finish()
		}
	})
	server := httptest.NewServer(mux)
	defer server.Close()
	for _, route := range []string{"legacy", "deflate", "sse"} {
		var first, complete []time.Duration
		var wireBytes, socketReads []int
		for range 25 {
			start := time.Now()
			initial, duration, bytes, reads := run(server.URL, route, total, start)
			first, complete = append(first, initial), append(complete, duration)
			wireBytes, socketReads = append(wireBytes, bytes), append(socketReads, reads)
		}
		sort.Slice(first, func(i, j int) bool { return first[i] < first[j] })
		sort.Slice(complete, func(i, j int) bool { return complete[i] < complete[j] })
		sort.Ints(wireBytes)
		sort.Ints(socketReads)
		fmt.Printf("%s: first median/p95=%s/%s complete=%s/%s wire bytes=%d socket reads=%d\n", route, first[12], first[23], complete[12], complete[23], wireBytes[12], socketReads[12])
	}
}

func run(origin, route string, total int, start time.Time) (time.Duration, time.Duration, int, int) {
	var connection *meter
	dial := func(network, address string) (net.Conn, error) {
		raw, err := net.DialTimeout(network, address, 5*time.Second)
		if err != nil {
			return nil, err
		}
		connection = &meter{Conn: raw, stats: make(chan [2]int, 1)}
		_ = connection.SetDeadline(time.Now().Add(10 * time.Second))
		return connection, nil
	}
	var next func() (packet, error)
	if route == "sse" {
		client := &http.Client{Transport: &http.Transport{Dial: dial, DisableKeepAlives: true, DisableCompression: true}, Timeout: 10 * time.Second}
		request, err := http.NewRequest(http.MethodGet, origin+"/sse", nil)
		if err != nil {
			log.Fatal(err)
		}
		request.Header.Set("Accept-Encoding", "gzip")
		response, err := client.Do(request)
		if err != nil {
			log.Fatal(err)
		}
		defer response.Body.Close()
		compressed, err := gzip.NewReader(response.Body)
		if err != nil {
			log.Fatal(err)
		}
		defer compressed.Close()
		reader := bufio.NewScanner(compressed)
		next = func() (packet, error) {
			for reader.Scan() {
				if reader.Text() == "event: done" {
					return packet{Event: "done"}, nil
				}
				if payload, ok := strings.CutPrefix(reader.Text(), "data: "); ok {
					message := packet{Event: "marker", Marker: &measurement{}}
					return message, json.Unmarshal([]byte(payload), message.Marker)
				}
			}
			return packet{}, fmt.Errorf("SSE ended early: %v", reader.Err())
		}
	} else {
		dialer := gorilla.Dialer{NetDial: dial, EnableCompression: route == "deflate"}
		websocket, response, err := dialer.Dial("ws"+strings.TrimPrefix(origin, "http")+"/"+route, http.Header{"Origin": {origin}})
		if err != nil {
			log.Fatal(err)
		}
		defer websocket.Close()
		if route == "deflate" && !strings.Contains(response.Header.Get("Sec-WebSocket-Extensions"), "permessage-deflate") {
			log.Fatal("deflate not negotiated")
		}
		next = func() (packet, error) { var message packet; err := websocket.ReadJSON(&message); return message, err }
	}
	var first time.Duration
	for index := 0; index <= total; index++ {
		message, err := next()
		if err != nil {
			log.Fatal(err)
		}
		if index == total {
			if message.Event != "done" {
				log.Fatal("missing done")
			}
			stats := <-connection.stats
			return first, time.Since(start), stats[0], stats[1]
		}
		if message.Marker == nil || message.Marker.ID != index {
			log.Fatal("measurement changed")
		}
		if index == 0 {
			first = time.Since(start)
		}
	}
	panic("unreachable")
}
