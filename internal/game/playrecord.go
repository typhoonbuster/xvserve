package game

import (
	"encoding/json"
	"math"
)

// Play records.
//
// The game uploads the statistics of the account (update_playrecord, JSON),
// which the server keeps, and shows the play records of characters in their
// player information ("game data"), which it asks the API and the Hall
// servers for.

// PlayData is what the game uploads about an account: the number of its
// save and its statistics. The server keeps the known fields only, as JSON.
type PlayData struct {
	StorageID uint64    `json:"storageId"` // the game's save number
	Stats     PlayStats `json:"playRecord"`
}

// ParsePlayData reads uploaded or saved play data. The teachers the game
// cannot show (see PlayRecord.Teachers) are dropped.
func ParsePlayData(data []byte) (*PlayData, bool) {
	var d PlayData
	if len(data) == 0 || json.Unmarshal(data, &d) != nil {
		return nil, false
	}
	if max := len(PlayRecord{}.Teachers); len(d.Stats.Teachers) > max {
		d.Stats.Teachers = d.Stats.Teachers[:max]
	}
	return &d, true
}

// PlayStats are the statistics of an account.
type PlayStats struct {
	TpqClearCount               uint16   `json:"tpqClearCount"`
	OfflineTMQClearCount        uint16   `json:"offlineTMQClearCount"`
	OnlineTMQClearCount         uint16   `json:"onlineTMQClearCount"`
	FreeBattleCount             uint16   `json:"freeBattleCount"`
	PlayerMatchCount            uint16   `json:"playerMatchCount"`
	RankMatchCount              uint16   `json:"rankMatchCount"`
	TenkaichiBudokaiCount       uint16   `json:"tenkaichiBudokaiCount"`
	NoDamageClearCount          uint16   `json:"noDamageClearCount"`
	ShenlongCount               uint16   `json:"shenlongCount"`
	UltimateKOCount             uint16   `json:"ultimateKOCount"`
	OnlineEventCount            uint16   `json:"onlineEventCount"`
	PartyJoiningCount           uint16   `json:"partyJoiningCount"`
	OneVsOneBattleCount         uint16   `json:"oneVsOneBattleCount"`
	OneVsOneWinCount            uint16   `json:"oneVsOneWinCount"`
	OneVsOneLossCount           uint16   `json:"oneVsOneLossCount"`
	TwoVsTwoBattleCount         uint16   `json:"twoVsTwoBattleCount"`
	TwoVsTwoWinCount            uint16   `json:"twoVsTwoWinCount"`
	TwoVsTwoLossCount           uint16   `json:"twoVsTwoLossCount"`
	ThreeVsThreeBattleCount     uint16   `json:"threeVsThreeBattleCount"`
	ThreeVsThreeWinCount        uint16   `json:"threeVsThreeWinCount"`
	ThreeVsThreeLossCount       uint16   `json:"threeVsThreeLossCount"`
	DragonBallCount             uint16   `json:"dragonBallCount"`
	DefeatedEnemyCount          uint16   `json:"defeatedEnemyCount"`
	JustGuardCount              uint16   `json:"justGuardCount"`
	RevivingCount               uint16   `json:"revivingCount"`
	HelpingDuration             uint32   `json:"helpingDuration"`
	ExtraMissionAchievementRate uint8    `json:"extraMissionAchievementRate"`
	CostumeCompletionRate       uint8    `json:"costumeCompletionRate"`
	TpqAchievementRate          uint8    `json:"tpqAchievementRate"`
	TmqAchievementRate          uint8    `json:"tmqAchievementRate"`
	CraftRecipeCompletionRate   uint8    `json:"craftRecipeCompletionRate"`
	TotalCompletionRate         uint8    `json:"totalCompletionRate"`
	Teachers                    []uint32 `json:"teachers"`
	CurrentTeacher              int      `json:"currentTeacher"` // 1-based, 0 = none
	KidanAttackRate             uint8    `json:"kidanAttackRate"`
	StrikingAttackRate          uint8    `json:"strikingAttackRate"`
	KidanTechRate               uint8    `json:"kidanTechRate"`
	StrikingTechRate            uint8    `json:"strikingTechRate"`
	ThrowingTechRate            uint8    `json:"throwingTechRate"`
	ParryRate                   uint8    `json:"parryRate"`
	BuffRate                    uint8    `json:"buffRate"`
	GuardRate                   uint8    `json:"guardRate"`
}

// PlayRecord is a play record as the game reads it (213 bytes), the
// statistics of the account of a character. The counts are not in the
// order of the uploaded JSON.
type PlayRecord struct {
	ID CharacterID

	TpqClear, OfflineTMQClear, OnlineTMQClear, FreeBattle, PlayerMatch, RankMatch uint16
	OneVsOneBattle, OneVsOneWin, OneVsOneLoss                                     uint16
	TwoVsTwoBattle, TwoVsTwoWin, TwoVsTwoLoss                                     uint16
	ThreeVsThreeBattle, ThreeVsThreeWin, ThreeVsThreeLoss                         uint16
	TenkaichiBudokai, NoDamageClear, Shenlong, UltimateKO, DragonBall             uint16
	OnlineEvent, DefeatedEnemy, PartyJoining, JustGuard, Reviving                 uint16
	HelpingDuration                                                               uint32

	// Completion rates.
	ExtraMission, Costume, Tpq, Tmq, CraftRecipe, Total uint8

	Teachers       [17]uint32 // teacher ids, see teacherMask
	CurrentTeacher uint8      // 1-based, 0 = none

	// Battle style rates.
	KidanAttack, StrikingAttack, KidanTech, StrikingTech, ThrowingTech, Parry, Buff, Guard uint8

	Tournaments [16]int32 // tournament records: none (noTournamentRecord)
	Reserved    [4]uint8
}

// teacherMask keeps the 29 bits of a teacher id.
const teacherMask = 1<<29 - 1

// noTournamentRecord marks an empty tournament record.
const noTournamentRecord = math.MaxInt32

// PlayRecordOf is the play record of character id with the play data its
// account saved (zeros when there is none).
func PlayRecordOf(id CharacterID, saved []byte) PlayRecord {
	if d, ok := ParsePlayData(saved); ok {
		return NewPlayRecord(id, &d.Stats)
	}
	return NewPlayRecord(id, nil)
}

// NewPlayRecord is the play record of character id with the statistics of
// its account (zeros when nil).
func NewPlayRecord(id CharacterID, st *PlayStats) PlayRecord {
	p := PlayRecord{ID: id}
	for i := range p.Tournaments {
		p.Tournaments[i] = noTournamentRecord
	}
	if st == nil {
		return p
	}
	p.TpqClear, p.OfflineTMQClear, p.OnlineTMQClear = st.TpqClearCount, st.OfflineTMQClearCount, st.OnlineTMQClearCount
	p.FreeBattle, p.PlayerMatch, p.RankMatch = st.FreeBattleCount, st.PlayerMatchCount, st.RankMatchCount
	p.OneVsOneBattle, p.OneVsOneWin, p.OneVsOneLoss = st.OneVsOneBattleCount, st.OneVsOneWinCount, st.OneVsOneLossCount
	p.TwoVsTwoBattle, p.TwoVsTwoWin, p.TwoVsTwoLoss = st.TwoVsTwoBattleCount, st.TwoVsTwoWinCount, st.TwoVsTwoLossCount
	p.ThreeVsThreeBattle, p.ThreeVsThreeWin, p.ThreeVsThreeLoss = st.ThreeVsThreeBattleCount, st.ThreeVsThreeWinCount, st.ThreeVsThreeLossCount
	p.TenkaichiBudokai, p.NoDamageClear, p.Shenlong = st.TenkaichiBudokaiCount, st.NoDamageClearCount, st.ShenlongCount
	p.UltimateKO, p.DragonBall, p.OnlineEvent = st.UltimateKOCount, st.DragonBallCount, st.OnlineEventCount
	p.DefeatedEnemy, p.PartyJoining, p.JustGuard, p.Reviving = st.DefeatedEnemyCount, st.PartyJoiningCount, st.JustGuardCount, st.RevivingCount
	p.HelpingDuration = st.HelpingDuration
	p.ExtraMission, p.Costume, p.Tpq = st.ExtraMissionAchievementRate, st.CostumeCompletionRate, st.TpqAchievementRate
	p.Tmq, p.CraftRecipe, p.Total = st.TmqAchievementRate, st.CraftRecipeCompletionRate, st.TotalCompletionRate
	for i, t := range st.Teachers[:min(len(st.Teachers), len(p.Teachers))] {
		p.Teachers[i] = t & teacherMask
	}
	p.CurrentTeacher = uint8(st.CurrentTeacher)
	p.KidanAttack, p.StrikingAttack, p.KidanTech, p.StrikingTech = st.KidanAttackRate, st.StrikingAttackRate, st.KidanTechRate, st.StrikingTechRate
	p.ThrowingTech, p.Parry, p.Buff, p.Guard = st.ThrowingTechRate, st.ParryRate, st.BuffRate, st.GuardRate
	return p
}
