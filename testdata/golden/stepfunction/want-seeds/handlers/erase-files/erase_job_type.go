package erasefiles

// EraseJob is what a step gives the function, EraseFiles of the step function close-account, as JSON. AWS keeps it for 90 days, so
// have IDs in it, and no content.
//
// rdk created this file once, with no fields; it is yours to fill in, and rdk will not touch it again.
type EraseJob struct{}
