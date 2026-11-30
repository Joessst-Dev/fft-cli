---
"fft": minor
---

`fft-network.yaml` expectations can now assert what a facility holds in its own fields with `has`, not only how it is reached. A key is a field path (`address.country`, `address.postalCode`, `customAttributes.<key>`; dots go into nested objects and `[]` takes each element of a list), and a field names one of `equals`, `contains`, `in`, `exists` or `notExists`. `has` stands alone or beside `reachableFrom`, which is no longer required, and `fft network check` reports one `expect` finding per facility that fails it, naming the field and the value it holds (`evidence.has` under `-o json`) without sending a request. `fft network config validate` refuses an unknown predicate or field path, and, given a snapshot, names a field no facility carries. The JSON Schema also accepts an unquoted number or boolean as a `where` value, as the file already did.
