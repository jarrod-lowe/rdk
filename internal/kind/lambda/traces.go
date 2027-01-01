package lambda

// TracesPolicy is the longer of the two policies that the module gives the role about traces, which is the one for a
// function whose traces are recorded. It is here for its size, as all the policies of a role share one limit.
const TracesPolicy = `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":["xray:PutTraceSegments","xray:PutTelemetryRecords"],"Resource":"*"}]}`

// TracesPolicySize is its length as IAM counts it.
const TracesPolicySize = len(TracesPolicy)
