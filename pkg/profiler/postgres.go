package profiler

import (
	"context"
	"fmt"
	"time"
)

type postgresCounters struct {
	readBlocks, cachedBlocks, returnedTuples, fetchedTuples, temporaryBytes int64
	reset                                                                   string
}

func (service *Service) postgresSnapshot() *postgresCounters {
	if service.driver != "pgx" || service.db == nil {
		return nil
	}
	boundary, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var counters postgresCounters
	err := service.db.QueryRowContext(boundary, `SELECT blks_read,blks_hit,tup_returned,tup_fetched,temp_bytes,
		COALESCE(CAST(stats_reset AS TEXT),'') FROM pg_stat_database WHERE datname=current_database()`).
		Scan(&counters.readBlocks, &counters.cachedBlocks, &counters.returnedTuples, &counters.fetchedTuples, &counters.temporaryBytes, &counters.reset)
	if err != nil {
		return nil
	}
	return &counters
}

func formatPostgresDelta(before, after *postgresCounters) string {
	if before == nil && after == nil {
		return ""
	}
	if before == nil || after == nil || before.reset != after.reset {
		return "PostgreSQL database counter deltas unavailable.\n"
	}
	return fmt.Sprintf("PostgreSQL database deltas (all sessions): blocks read=%d, buffer hits=%d, tuples returned by scans=%d, tuples fetched=%d, temporary bytes=%d. Block reads can be satisfied by the OS page cache.\n",
		after.readBlocks-before.readBlocks, after.cachedBlocks-before.cachedBlocks,
		after.returnedTuples-before.returnedTuples, after.fetchedTuples-before.fetchedTuples, after.temporaryBytes-before.temporaryBytes)
}
