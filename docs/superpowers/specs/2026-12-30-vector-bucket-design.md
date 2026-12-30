# A vector bucket

**Status:** approved on 30 December 2026 (DD-67), and built. The live test is still to come.

`kind: vector-bucket` makes an Amazon S3 Vectors bucket, for searches by meaning. Functions make the indexes in it.

```yaml
kind: vector-bucket
name: search
description: Finds notes by their meaning
```

There are no other fields. The bucket has S3's own encryption, rdk's usual tags, and the name `<project>-<environment>-<name>`. That name has to be
free in the account and Region only.

## Connections

```yaml
connections:
  search:
    - { profile: make-indexes, index: "notes-*" }
    - { profile: fill, index: "notes-*" }
```

| Profile | Actions of `s3vectors` | On |
| --- | --- | --- |
| `search` | `QueryVectors`, `GetVectors`, `ListVectors`, `GetIndex` | indexes |
| `fill` | `PutVectors`, `DeleteVectors`, `GetIndex` | indexes |
| `make-indexes` | `CreateIndex`, `UpdateMetadataConfiguration`, `GetIndex` | indexes |
| `delete-indexes` | `DeleteIndex`, `GetIndex` | indexes |
| `list-indexes` | `ListIndexes` | the bucket |

- **`profile` has no default.** A refusal lists the five.
- **`index`** is a whole name, or the start of some and a `*`. Without it, a profile is for every index. It works in `limits`, as `index: "${user}"`.
- **Refused:** `index` with `list-indexes` (`connection-index-refused`), and `list-indexes` in a limit (`limit-target-cannot-narrow`).
- The function gets `<NAME>_VECTOR_BUCKET_NAME` and `<NAME>_VECTOR_BUCKET_ARN`.

## Roles

| Who | May do | To what |
| --- | --- | --- |
| Both deploy roles | `GetVectorBucket`, `ListTagsForResource` | the environment's buckets, by name and tags |
| The apply role | `CreateVectorBucket`, `DeleteVectorBucket`, `TagResource`, `UntagResource` | the same |
| A function, at most (the boundary) | the actions of the five profiles | the environment's buckets and their indexes, by the tags of the bucket |

An ARN pattern for buckets that ends in `*` covers their indexes too. So the apply role has no action on an index, and no wildcard. Its tags hold it as well: an index that a function
made has none.

## What Terraform does

It makes, tags and deletes the bucket, and never looks at an index. AWS refuses to delete a bucket that has one, so the deployment fails and nothing is lost. The plan in a pull
request warns of a bucket that would be deleted or replaced.

## What the live test has to show

- The bucket is made, with the tags in the request, and is tagged again after a new description.
- Each profile can do what it says, and is refused the rest. So is an index in another environment's bucket.
- A search with a filter works, and an index with fields for text search can be made.
- `limits` hold a caller to one index.
- A plan is empty after a function made an index, and a deletion is refused while there is one.
- How soon after a deployment the tags count.
