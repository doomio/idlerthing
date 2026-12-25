// idlerthing — a lightweight, self-hosted inventory for hosting services.
// Copyright (C) 2026 AlteredParadox
//
// This program is free software: you can redistribute it and/or modify it
// under the terms of the GNU Affero General Public License as published by
// the Free Software Foundation, either version 3 of the License, or (at your
// option) any later version.
//
// This program is distributed in the hope that it will be useful, but WITHOUT
// ANY WARRANTY; without even the implied warranty of MERCHANTABILITY or
// FITNESS FOR A PARTICULAR PURPOSE. See the GNU Affero General Public License
// for more details.
//
// You should have received a copy of the GNU Affero General Public License
// along with this program. If not, see <https://www.gnu.org/licenses/>.

package web

import (
	"context"
	"log/slog"
	"time"
)

// RunPMSync refreshes keyed providers at startup and then periodically.
// The interval is read after each cycle, so Settings changes take effect on the
// next wake. A cycle that failed waits pmSyncRetryDelay instead, so a transient
// fault at startup does not freeze the fleet page for the rest of the interval.
func (s *Server) RunPMSync(ctx context.Context, after func(time.Duration) <-chan time.Time) {
	wait := pmSyncRetryDelay
	for ctx.Err() == nil {
		if kind, _ := s.syncPM(ctx); kind == "ok" {
			wait = s.pmSyncInterval(ctx)
		} else {
			wait = pmSyncRetryDelay
			slog.Info("PM sync cycle failed, retrying early", "in", wait)
		}
		select {
		case <-ctx.Done():
			return
		case <-after(wait):
		}
	}
}

// pmSyncRetryDelay is the gap after a failed cycle. A whole configured interval
// (360 minutes by default) is the right price for a successful fetch that found
// nothing new; it is the wrong price for a request that never got an answer.
const pmSyncRetryDelay = 5 * time.Minute

// pmSyncInterval reads the configured period. A settings row that cannot be
// read is not a reason to stop syncing, and an out-of-range value cannot be
// stored by the settings form, so both fall back rather than stall the loop.
func (s *Server) pmSyncInterval(ctx context.Context) time.Duration {
	var minutes int
	if err := s.db.QueryRowContext(ctx, "SELECT pm_sync_interval_minutes FROM settings WHERE id=1").Scan(&minutes); err != nil {
		if ctx.Err() == nil {
			slog.Error("read PM sync interval", "err", err)
		}
		minutes = 15
	}
	if minutes < 15 || minutes > 10080 {
		minutes = 360
	}
	return time.Duration(minutes) * time.Minute
}
