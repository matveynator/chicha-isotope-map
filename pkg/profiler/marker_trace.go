package profiler

import (
	"context"
	"fmt"
	"sort"
	"strings"
)

type markerTraceKey struct{}

type markerTraceScope struct {
	requestID string
	region    int
}

func markerScope(ctx context.Context) markerTraceScope {
	scope, _ := ctx.Value(markerTraceKey{}).(markerTraceScope)
	return scope
}

// MarkerRegion associates diagnostic observations with a single region on the HTTP boundary.
func MarkerRegion(ctx context.Context, region int) context.Context {
	scope := markerScope(ctx)
	if scope.requestID == "" {
		return ctx
	}
	scope.region = region
	return context.WithValue(ctx, markerTraceKey{}, scope)
}

func collectMarkerTrace(traces map[markerTraceScope]map[string]*routeStats, omitted *uint64, event observation) {
	if event.marker.requestID == "" {
		return
	}
	stages := traces[event.marker]
	if stages == nil {
		if len(traces) >= 4096 {
			(*omitted)++
			return
		}
		stages = make(map[string]*routeStats)
		traces[event.marker] = stages
	}
	stage := stages[event.route]
	if stage == nil {
		stage = &routeStats{}
		stages[event.route] = stage
	}
	stage.count++
	stage.total += event.elapsed
	stage.maximum = max(stage.maximum, event.elapsed)
	stage.value += event.value
}

func formatMarkerTraces(traces map[markerTraceScope]map[string]*routeStats, omitted uint64) string {
	if len(traces) == 0 {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "\n## Marker request and region traces\n%d observed scopes, %d observations omitted by the scope limit. Queue drops are not measured. Region -1 is the shared HTTP response. Region flushes can contain frames from several regions. Stage wall times overlap. Dispatch queue time measures the application queue. Go scheduler runnable latency is reported process-wide. SQL rows counted here are rows returned to Go.\n\n", len(traces), omitted)
	scopes := make([]markerTraceScope, 0, len(traces))
	for scope := range traces {
		scopes = append(scopes, scope)
	}
	sort.Slice(scopes, func(i, j int) bool {
		left, right := scopes[i], scopes[j]
		for _, stage := range []string{"stage:markers/region-wall", "/api/marker-regions/stream"} {
			var leftWall, rightWall float64
			if stats := traces[left][stage]; stats != nil {
				leftWall = ms(stats.total)
			}
			if stats := traces[right][stage]; stats != nil {
				rightWall = ms(stats.total)
			}
			if leftWall != rightWall {
				return leftWall > rightWall
			}
		}
		if left.requestID != right.requestID {
			return left.requestID < right.requestID
		}
		return left.region < right.region
	})
	for _, scope := range scopes {
		stages := traces[scope]
		names := make([]string, 0, len(stages))
		for name := range stages {
			names = append(names, name)
		}
		sort.Strings(names)
		fmt.Fprintf(&b, "- `%s` region %d.", scope.requestID, scope.region)
		for _, name := range names {
			stage := stages[name]
			if strings.HasPrefix(name, "counter:") {
				fmt.Fprintf(&b, " %s=%d.", strings.TrimPrefix(name, "counter:"), stage.value)
			} else {
				fmt.Fprintf(&b, " %s=%.2f ms (%d calls, max %.2f).", strings.TrimPrefix(name, "stage:"), ms(stage.total), stage.count, ms(stage.maximum))
			}
		}
		b.WriteByte('\n')
	}
	return b.String()
}

func formatMarkerTracesCompact(report string) string {
	lines := strings.SplitN(report, "\n", 30)
	if len(lines) < 30 {
		return report
	}
	return strings.Join(lines[:29], "\n") + "\n- Additional scopes in the full report.\n"
}
