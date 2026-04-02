package subfeature

import "math"

//go:generate stringer -type=SubFeature
type SubFeature uint32

func (s SubFeature) Error() string {
	return "failed when getting subfeature: " + s.String()
}

const (
	IN_INPUT       SubFeature = 0x000
	IN_MIN         SubFeature = 0x001
	IN_MAX         SubFeature = 0x002
	IN_LCRIT       SubFeature = 0x003
	IN_CRIT        SubFeature = 0x004
	IN_AVERAGE     SubFeature = 0x005
	IN_LOWEST      SubFeature = 0x006
	IN_HIGHEST     SubFeature = 0x007
	IN_ALARM       SubFeature = 0x080
	IN_MIN_ALARM   SubFeature = 0x081
	IN_MAX_ALARM   SubFeature = 0x082
	IN_BEEP        SubFeature = 0x083
	IN_LCRIT_ALARM SubFeature = 0x084
	IN_CRIT_ALARM  SubFeature = 0x085

	FAN_INPUT     SubFeature = 0x100
	FAN_MIN       SubFeature = 0x101
	FAN_MAX       SubFeature = 0x102
	FAN_ALARM     SubFeature = 0x180
	FAN_FAULT     SubFeature = 0x181
	FAN_DIV       SubFeature = 0x182
	FAN_BEEP      SubFeature = 0x183
	FAN_PULSES    SubFeature = 0x184
	FAN_MIN_ALARM SubFeature = 0x185
	FAN_MAX_ALARM SubFeature = 0x186

	TEMP_INPUT           SubFeature = 0x200
	TEMP_MAX             SubFeature = 0x201
	TEMP_MAX_HYST        SubFeature = 0x202
	TEMP_MIN             SubFeature = 0x203
	TEMP_CRIT            SubFeature = 0x204
	TEMP_CRIT_HYST       SubFeature = 0x205
	TEMP_LCRIT           SubFeature = 0x206
	TEMP_EMERGENCY       SubFeature = 0x207
	TEMP_EMERGENCY_HYST  SubFeature = 0x208
	TEMP_LOWEST          SubFeature = 0x209
	TEMP_HIGHEST         SubFeature = 0x20a
	TEMP_MIN_HYST        SubFeature = 0x20b
	TEMP_LCRIT_HYST      SubFeature = 0x20c
	TEMP_ALARM           SubFeature = 0x280
	TEMP_MAX_ALARM       SubFeature = 0x281
	TEMP_MIN_ALARM       SubFeature = 0x282
	TEMP_CRIT_ALARM      SubFeature = 0x283
	TEMP_FAULT           SubFeature = 0x284
	TEMP_TYPE            SubFeature = 0x285
	TEMP_OFFSET          SubFeature = 0x286
	TEMP_BEEP            SubFeature = 0x287
	TEMP_EMERGENCY_ALARM SubFeature = 0x288
	TEMP_LCRIT_ALARM     SubFeature = 0x289

	POWER_AVERAGE          SubFeature = 0x300
	POWER_AVERAGE_HIGHEST  SubFeature = 0x301
	POWER_AVERAGE_LOWEST   SubFeature = 0x302
	POWER_INPUT            SubFeature = 0x303
	POWER_INPUT_HIGHEST    SubFeature = 0x304
	POWER_INPUT_LOWEST     SubFeature = 0x305
	POWER_CAP              SubFeature = 0x306
	POWER_CAP_HYST         SubFeature = 0x307
	POWER_MAX              SubFeature = 0x308
	POWER_CRIT             SubFeature = 0x309
	POWER_MIN              SubFeature = 0x30a
	POWER_LCRIT            SubFeature = 0x30b
	POWER_AVERAGE_INTERVAL SubFeature = 0x380
	POWER_ALARM            SubFeature = 0x381
	POWER_CAP_ALARM        SubFeature = 0x382
	POWER_MAX_ALARM        SubFeature = 0x383
	POWER_CRIT_ALARM       SubFeature = 0x384
	POWER_MIN_ALARM        SubFeature = 0x385
	POWER_LCRIT_ALARM      SubFeature = 0x386

	ENERGY_INPUT SubFeature = 0x400

	CURR_INPUT       SubFeature = 0x500
	CURR_MIN         SubFeature = 0x501
	CURR_MAX         SubFeature = 0x502
	CURR_LCRIT       SubFeature = 0x503
	CURR_CRIT        SubFeature = 0x504
	CURR_AVERAGE     SubFeature = 0x505
	CURR_LOWEST      SubFeature = 0x506
	CURR_HIGHEST     SubFeature = 0x507
	CURR_ALARM       SubFeature = 0x580
	CURR_MIN_ALARM   SubFeature = 0x581
	CURR_MAX_ALARM   SubFeature = 0x582
	CURR_BEEP        SubFeature = 0x583
	CURR_LCRIT_ALARM SubFeature = 0x584
	CURR_CRIT_ALARM  SubFeature = 0x585

	HUMIDITY_INPUT SubFeature = 0x600

	VID SubFeature = 0x1000

	INTRUSION_ALARM SubFeature = 0x1100
	INTRUSION_BEEP  SubFeature = 0x1101

	BEEP_ENABLE SubFeature = 0x1800

	UNKNOWN SubFeature = math.MaxUint32
)
