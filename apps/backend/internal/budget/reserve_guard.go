//go:build !integration || !plant_noguard

package budget

const reserveGuard = " AND limit_amount - spent - reserved >= $2"
