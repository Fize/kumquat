package sharding

import (
	"hash/fnv"
)

type ShardManager struct {
	ShardID     int
	TotalShards int
}

func NewShardManager(shardID, totalShards int) *ShardManager {
	if totalShards < 1 {
		totalShards = 1
	}
	return &ShardManager{
		ShardID:     shardID,
		TotalShards: totalShards,
	}
}

func (s *ShardManager) IsResponsibleFor(key string) bool {
	if s.TotalShards <= 1 {
		return true
	}
	h := fnv.New32a()
	h.Write([]byte(key))
	return int(h.Sum32())%s.TotalShards == s.ShardID
}
