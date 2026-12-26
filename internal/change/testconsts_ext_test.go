package change_test

// Test literals that recur in this package: one name per value, so a contract string is spelled once.
const (
	addColAXSQL = "ALTER TABLE `cat`.`sch`.`tbl` ADD COLUMN `a` INT COMMENT 'x'"
	litAbc      = "abc"
	litCat      = "cat"
	litItS      = "it's"
	litOld      = "old"
	litOrder    = "order"
	litOrders   = "orders"
	litProd     = "prod"
	litSch      = "sch"
	litSilver   = "silver"
	multiline   = "a\nb"
	typBIGINT   = "BIGINT"
	typINT      = "INT"
	typSTRING   = "STRING"
)
