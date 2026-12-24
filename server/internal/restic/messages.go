package restic

import (
	"encoding/json"
	"time"
)

// 下面的类型对应 restic 0.20.0 的 JSON 输出（docs/03 §1.2，testdata 里有真实样本）。
// 只列出用到的字段；不认识的字段和消息类型直接忽略，restic 的新版本可能随时增加。

// BackupStatus 是 backup 的进度（message_type=status）。
type BackupStatus struct {
	PercentDone      float64  `json:"percent_done"`
	TotalFiles       int64    `json:"total_files"`
	FilesDone        int64    `json:"files_done"`
	TotalBytes       int64    `json:"total_bytes"`
	BytesDone        int64    `json:"bytes_done"`
	ErrorCount       int64    `json:"error_count"`
	SecondsElapsed   int64    `json:"seconds_elapsed"`
	SecondsRemaining int64    `json:"seconds_remaining"`
	CurrentFiles     []string `json:"current_files"`
}

// BackupSummary 是 backup 的汇总（message_type=summary）。
type BackupSummary struct {
	FilesNew            int64     `json:"files_new"`
	FilesChanged        int64     `json:"files_changed"`
	FilesUnmodified     int64     `json:"files_unmodified"`
	DirsNew             int64     `json:"dirs_new"`
	DirsChanged         int64     `json:"dirs_changed"`
	DirsUnmodified      int64     `json:"dirs_unmodified"`
	DataAdded           int64     `json:"data_added"`
	DataAddedPacked     int64     `json:"data_added_packed"`
	TotalFilesProcessed int64     `json:"total_files_processed"`
	TotalBytesProcessed int64     `json:"total_bytes_processed"`
	TotalDuration       float64   `json:"total_duration"`
	BackupStart         time.Time `json:"backup_start"`
	BackupEnd           time.Time `json:"backup_end"`
	SnapshotID          string    `json:"snapshot_id"`
}

// FileError 是单个文件读不了（message_type=error，在标准错误里）。
type FileError struct {
	Error struct {
		Message string `json:"message"`
	} `json:"error"`
	During string `json:"during"`
	Item   string `json:"item"`
}

// RestoreStatus 是 restore 的进度。
type RestoreStatus struct {
	PercentDone    float64 `json:"percent_done"`
	TotalFiles     int64   `json:"total_files"`
	FilesRestored  int64   `json:"files_restored"`
	FilesSkipped   int64   `json:"files_skipped"`
	TotalBytes     int64   `json:"total_bytes"`
	BytesRestored  int64   `json:"bytes_restored"`
	BytesSkipped   int64   `json:"bytes_skipped"`
	SecondsElapsed int64   `json:"seconds_elapsed"`
}

// RestoreSummary 是 restore 的汇总。
type RestoreSummary struct {
	TotalFiles    int64 `json:"total_files"`
	FilesRestored int64 `json:"files_restored"`
	FilesSkipped  int64 `json:"files_skipped"`
	TotalBytes    int64 `json:"total_bytes"`
	BytesRestored int64 `json:"bytes_restored"`
	BytesSkipped  int64 `json:"bytes_skipped"`
}

// Snapshot 是 snapshots 的一项。
type Snapshot struct {
	ID       string    `json:"id"`
	ShortID  string    `json:"short_id"`
	Time     time.Time `json:"time"`
	Parent   string    `json:"parent"`
	Tree     string    `json:"tree"`
	Paths    []string  `json:"paths"`
	Hostname string    `json:"hostname"`
	Tags     []string  `json:"tags"`
	// Summary 是生成这个快照的 backup 的汇总；restic 0.17 之前的快照没有
	Summary *BackupSummary `json:"summary"`
}

// Stats 是 stats --mode raw-data 的输出。
type Stats struct {
	TotalSize              int64   `json:"total_size"`
	TotalUncompressedSize  int64   `json:"total_uncompressed_size"`
	CompressionRatio       float64 `json:"compression_ratio"`
	CompressionSpaceSaving float64 `json:"compression_space_saving"`
	TotalBlobCount         int64   `json:"total_blob_count"`
	SnapshotsCount         int64   `json:"snapshots_count"`
}

// ForgetGroup 是 forget 输出的一组：保留的和删除的快照。
type ForgetGroup struct {
	Keep   []Snapshot `json:"keep"`
	Remove []Snapshot `json:"remove"`
}

// CheckSummary 是 check 的汇总。
type CheckSummary struct {
	NumErrors          int64    `json:"num_errors"`
	BrokenPacks        []string `json:"broken_packs"`
	SuggestRepairIndex bool     `json:"suggest_repair_index"`
	SuggestPrune       bool     `json:"suggest_prune"`
}

// PruneSummary 是 prune 的汇总，只取回收的空间和剩余的大小。
type PruneSummary struct {
	Bytes struct {
		RemoveTotal int64 `json:"remove_total"`
		Remaining   int64 `json:"remaining"`
		Total       int64 `json:"total"`
	} `json:"bytes"`
}

// TagChanged 是 tag 改动一个快照时的输出：快照 ID 会变（docs/03 §4.3）。
type TagChanged struct {
	OldSnapshotID string `json:"old_snapshot_id"`
	NewSnapshotID string `json:"new_snapshot_id"`
}

// Change 是 diff 的一项（message_type=change）。Modifier 是 restic diff 的标记：+ - U M T ?（docs/05 §14.2）。
type Change struct {
	Path     string `json:"path"`
	Modifier string `json:"modifier"`
}

// Node 是 ls 的一项（message_type=node），只取比较用的字段。
type Node struct {
	Name  string    `json:"name"`
	Type  string    `json:"type"`
	Path  string    `json:"path"`
	Size  int64     `json:"size"`
	Mtime time.Time `json:"mtime"`
}

// Initialized 是 init 的输出。
type Initialized struct {
	ID string `json:"id"`
}

// messageType 只解出 message_type，按它分发。
func messageType(line []byte) string {
	var m struct {
		MessageType string `json:"message_type"`
	}
	if json.Unmarshal(line, &m) != nil {
		return ""
	}
	return m.MessageType
}
