package dynamodbtable

import "github.com/jarrod-lowe/rdk/internal/schema"

const (
	// backupField and backupBlock are for backups what capacityField and capacityBlock are
	// for capacity.
	backupField = backupBlock + schema.PolicySuffix
	backupBlock = "backup"

	// noBackups is the word for none.
	noBackups = "none"

	// defaultBackupDays is rdk's own value, and AWS's most. The price is the same for any
	// number of days:
	// https://docs.aws.amazon.com/amazondynamodb/latest/developerguide/PointInTimeRecovery_Howitworks.html
	// The module's variables.tf has it too, and a test compares the two.
	defaultBackupDays = 35
)

var maxBackupDays = 35

// backup is what an entry under `backup` in a policy can set.
var backup = []schema.Field{
	{Name: "days", Type: schema.IntType, LessSafe: schema.LessSafeIf("backups-off", noBackups), Min: &one, Max: &maxBackupDays, Words: []string{noBackups}, RdkDefault: defaultBackupDays,
		Description: "How many days back an administrator can restore the table to, 1 to 35, or none, for no backups. AWS charges by the size of the table, and the same for any number of days. " +
			"Fewer days, or none, drops the older history at once.",
		Example: "35"},
}
