#include "native.h"
#include <cbl/CouchbaseLite.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

#define VS_CBL_CHUNK_SIZE 32768ULL

struct vs_cbl_db {
    CBLDatabase *database;
    CBLCollection *collection;
    CBLQuery *list_children_query;
    CBLQuery *list_children_with_nodes_query;
    CBLQuery *list_children_join_query;
};

struct vs_cbl_reader {
    const CBLDocument *document;
    FLValue blob_value;
    CBLBlobReadStream *stream;
    uint64_t stream_offset;
    int stream_position_valid;
};

struct vs_cbl_blob_writer {
    CBLBlobWriteStream *stream;
};

struct vs_cbl_blob {
    CBLBlob *blob;
};

static FLSlice slice_of(const char *value) {
    FLSlice s = { value, value ? strlen(value) : 0 };
    return s;
}

static void set_error(char *out, size_t cap, const CBLError *error) {
    if (!out || cap == 0) return;
    out[0] = '\0';
    if (!error || error->code == 0) return;
    FLSliceResult message = CBLError_Message(error);
    if (message.buf && message.size) {
        size_t n = message.size < cap - 1 ? message.size : cap - 1;
        memcpy(out, message.buf, n);
        out[n] = '\0';
    } else {
        snprintf(out, cap, "Couchbase Lite error domain=%d code=%d", error->domain, error->code);
    }
    FLSliceResult_Release(message);
}

static int copy_slice(FLSliceResult slice, char **out, size_t *out_len) {
    char *copy = (char *)malloc(slice.size + 1);
    if (!copy) return -1;
    if (slice.size) memcpy(copy, slice.buf, slice.size);
    copy[slice.size] = '\0';
    *out = copy;
    *out_len = slice.size;
    return 0;
}

int vs_cbl_open(const char *directory, const char *name, int full_sync, vs_cbl_db **out, char *error, size_t error_cap) {
    CBLError cbl_error = {0};
    CBLDatabaseConfiguration config = CBLDatabaseConfiguration_Default();
    config.directory = slice_of(directory);
    config.fullSync = full_sync != 0;
    CBLDatabase *database = CBLDatabase_Open(slice_of(name), &config, &cbl_error);
    if (!database) {
        set_error(error, error_cap, &cbl_error);
        return -1;
    }
    CBLCollection *collection = CBLDatabase_DefaultCollection(database, &cbl_error);
    if (!collection) {
        set_error(error, error_cap, &cbl_error);
        CBLDatabase_Close(database, NULL);
        CBLDatabase_Release(database);
        return -1;
    }
    vs_cbl_db *handle = (vs_cbl_db *)calloc(1, sizeof(vs_cbl_db));
    if (!handle) {
        CBLCollection_Release(collection);
        CBLDatabase_Close(database, NULL);
        CBLDatabase_Release(database);
        snprintf(error, error_cap, "out of memory");
        return -1;
    }
    CBLValueIndexConfiguration entry_index = {0};
    entry_index.expressionLanguage = kCBLN1QLLanguage;
    entry_index.expressions = FLSTR("type, account, parentId");
    if (!CBLCollection_CreateValueIndex(collection, FLSTR("v_sftp_directory_entries"), entry_index, &cbl_error)) {
        set_error(error, error_cap, &cbl_error);
        CBLCollection_Release(collection);
        CBLDatabase_Close(database, NULL);
        CBLDatabase_Release(database);
        free(handle);
        return -1;
    }
    handle->database = database;
    handle->collection = collection;
    *out = handle;
    return 0;
}

int vs_cbl_close(vs_cbl_db *db, char *error, size_t error_cap) {
    if (!db) return 0;
    if (db->list_children_query) CBLQuery_Release(db->list_children_query);
    if (db->list_children_with_nodes_query) CBLQuery_Release(db->list_children_with_nodes_query);
    if (db->list_children_join_query) CBLQuery_Release(db->list_children_join_query);
    CBLError cbl_error = {0};
    int ok = CBLDatabase_Close(db->database, &cbl_error);
    if (!ok) set_error(error, error_cap, &cbl_error);
    CBLCollection_Release(db->collection);
    CBLDatabase_Release(db->database);
    free(db);
    return ok ? 0 : -1;
}

int vs_cbl_begin(vs_cbl_db *db, char *error, size_t error_cap) {
    CBLError cbl_error = {0};
    if (!CBLDatabase_BeginTransaction(db->database, &cbl_error)) {
        set_error(error, error_cap, &cbl_error);
        return -1;
    }
    return 0;
}

int vs_cbl_end(vs_cbl_db *db, int commit, char *error, size_t error_cap) {
    CBLError cbl_error = {0};
    if (!CBLDatabase_EndTransaction(db->database, commit != 0, &cbl_error)) {
        set_error(error, error_cap, &cbl_error);
        return -1;
    }
    return 0;
}


int vs_cbl_get_child_id(vs_cbl_db *db, const char *parent_document_id,
                        const char *entry_document_id, const char *child_name,
                        char **node_id, size_t *node_id_len, int *is_directory,
                        char *error, size_t error_cap) {
    CBLError cbl_error = {0};

    /*
     * The indexed fsentry document is the normal namespace lookup path.
     * Resolve it first: fetching the parent document on every path segment
     * doubled native document lookups even after the legacy Children map had
     * been migrated. A present fsentry is only written by namespace mutation
     * transactions that require a directory parent. The parent document is
     * still checked on the legacy fallback path.
     */
    const CBLDocument *entry = CBLCollection_GetDocument(
        db->collection, slice_of(entry_document_id), &cbl_error);
    if (entry) {
        FLDict entry_props = CBLDocument_Properties(entry);
        FLString child = FLValue_AsString(FLDict_Get(entry_props, FLSTR("nodeId")));
        if (child.buf && child.size > 0) {
            char *copy = (char *)malloc(child.size + 1);
            if (!copy) {
                CBLDocument_Release(entry);
                snprintf(error, error_cap, "out of memory");
                return -1;
            }
            memcpy(copy, child.buf, child.size);
            copy[child.size] = '\0';
            *node_id = copy;
            *node_id_len = child.size;
            *is_directory = 1;
            CBLDocument_Release(entry);
            return 0;
        }
        CBLDocument_Release(entry);
        entry = NULL;
    } else if (cbl_error.code != 0) {
        set_error(error, error_cap, &cbl_error);
        return -1;
    }

    /* Compatibility path for pre-migration inline Children maps. */
    cbl_error = (CBLError){0};
    const CBLDocument *parent = CBLCollection_GetDocument(
        db->collection, slice_of(parent_document_id), &cbl_error);
    if (!parent) {
        if (cbl_error.code == 0) return 1;
        set_error(error, error_cap, &cbl_error);
        return -1;
    }

    FLDict props = CBLDocument_Properties(parent);
    *is_directory = FLValue_AsBool(FLDict_Get(props, FLSTR("directory")));
    if (!*is_directory) {
        CBLDocument_Release(parent);
        return 2;
    }

    FLDict children = FLValue_AsDict(FLDict_Get(props, FLSTR("children")));
    FLString child = FLValue_AsString(FLDict_Get(children, slice_of(child_name)));
    if (!child.buf || child.size == 0) {
        CBLDocument_Release(parent);
        return 3;
    }

    char *copy = (char *)malloc(child.size + 1);
    if (!copy) {
        CBLDocument_Release(parent);
        snprintf(error, error_cap, "out of memory");
        return -1;
    }
    memcpy(copy, child.buf, child.size);
    copy[child.size] = '\0';
    CBLDocument_Release(parent);
    *node_id = copy;
    *node_id_len = child.size;
    return 0;
}


int vs_cbl_get_entry_id(vs_cbl_db *db, const char *entry_document_id,
                        char **node_id, size_t *node_id_len,
                        char *error, size_t error_cap) {
    CBLError cbl_error = {0};
    const CBLDocument *entry = CBLCollection_GetDocument(
        db->collection, slice_of(entry_document_id), &cbl_error);
    if (!entry) {
        if (cbl_error.code == 0) return 1;
        set_error(error, error_cap, &cbl_error);
        return -1;
    }

    FLDict props = CBLDocument_Properties(entry);
    FLString child = FLValue_AsString(FLDict_Get(props, FLSTR("nodeId")));
    if (!child.buf || child.size == 0) {
        CBLDocument_Release(entry);
        return 1;
    }

    char *copy = (char *)malloc(child.size + 1);
    if (!copy) {
        CBLDocument_Release(entry);
        snprintf(error, error_cap, "out of memory");
        return -1;
    }
    memcpy(copy, child.buf, child.size);
    copy[child.size] = '\0';
    *node_id = copy;
    *node_id_len = child.size;
    CBLDocument_Release(entry);
    return 0;
}


int vs_cbl_get_child_node_json(vs_cbl_db *db, const char *parent_document_id,
                               const char *entry_document_id, const char *child_name,
                               char **node_document_id, size_t *node_document_id_len,
                               char **json, size_t *json_len, int *is_directory,
                               char *error, size_t error_cap) {
    if (!db || !parent_document_id || !entry_document_id || !child_name ||
        !node_document_id || !node_document_id_len || !json || !json_len || !is_directory) {
        snprintf(error, error_cap, "invalid child/node lookup arguments");
        return -1;
    }
    *node_document_id = NULL;
    *node_document_id_len = 0;
    *json = NULL;
    *json_len = 0;
    *is_directory = 0;

    char *child_id = NULL;
    size_t child_id_len = 0;
    int lookup = vs_cbl_get_child_id(db, parent_document_id, entry_document_id,
                                     child_name, &child_id, &child_id_len,
                                     is_directory, error, error_cap);
    if (lookup != 0) return lookup;

    CBLError cbl_error = {0};
    const CBLDocument *node = CBLCollection_GetDocument(
        db->collection, slice_of(child_id), &cbl_error);
    if (!node) {
        free(child_id);
        if (cbl_error.code == 0) {
            snprintf(error, error_cap, "directory entry references missing node document");
        } else {
            set_error(error, error_cap, &cbl_error);
        }
        return -1;
    }

    FLSliceResult body = CBLDocument_CreateJSON(node);
    int rc = copy_slice(body, json, json_len);
    FLSliceResult_Release(body);
    CBLDocument_Release(node);
    if (rc != 0) {
        free(child_id);
        snprintf(error, error_cap, "out of memory copying node document JSON");
        return -1;
    }
    *node_document_id = child_id;
    *node_document_id_len = child_id_len;
    return 0;
}

int vs_cbl_get_legacy_child_id(vs_cbl_db *db, const char *parent_document_id,
                               const char *child_name, char **node_id,
                               size_t *node_id_len, int *is_directory,
                               char *error, size_t error_cap) {
    CBLError cbl_error = {0};
    const CBLDocument *parent = CBLCollection_GetDocument(
        db->collection, slice_of(parent_document_id), &cbl_error);
    if (!parent) {
        if (cbl_error.code == 0) return 1;
        set_error(error, error_cap, &cbl_error);
        return -1;
    }

    FLDict props = CBLDocument_Properties(parent);
    *is_directory = FLValue_AsBool(FLDict_Get(props, FLSTR("directory")));
    if (!*is_directory) {
        CBLDocument_Release(parent);
        return 2;
    }

    FLDict children = FLValue_AsDict(FLDict_Get(props, FLSTR("children")));
    FLString child = FLValue_AsString(FLDict_Get(children, slice_of(child_name)));
    if (!child.buf || child.size == 0) {
        CBLDocument_Release(parent);
        return 3;
    }

    char *copy = (char *)malloc(child.size + 1);
    if (!copy) {
        CBLDocument_Release(parent);
        snprintf(error, error_cap, "out of memory");
        return -1;
    }
    memcpy(copy, child.buf, child.size);
    copy[child.size] = '\0';
    *node_id = copy;
    *node_id_len = child.size;
    CBLDocument_Release(parent);
    return 0;
}

static CBLQuery *get_directory_query(vs_cbl_db *db, CBLQuery **cached,
                                             const char *query_text,
                                             const char *account, const char *parent_id,
                                             char *error, size_t error_cap) {
    if (!*cached) {
        CBLError cbl_error = {0};
        int error_pos = -1;
        *cached = CBLDatabase_CreateQuery(db->database, kCBLN1QLLanguage,
            slice_of(query_text), &error_pos, &cbl_error);
        if (!*cached) {
            set_error(error, error_cap, &cbl_error);
            return NULL;
        }
    }

    FLMutableDict parameters = FLMutableDict_New();
    if (!parameters) {
        snprintf(error, error_cap, "could not allocate directory query parameters");
        return NULL;
    }
    FLMutableDict_SetString(parameters, FLSTR("ACCOUNT"), slice_of(account));
    FLMutableDict_SetString(parameters, FLSTR("PARENT"), slice_of(parent_id));
    CBLQuery_SetParameters(*cached, (FLDict)parameters);
    FLMutableDict_Release(parameters);
    return *cached;
}

int vs_cbl_list_children(vs_cbl_db *db, const char *account, const char *parent_id,
                         char **json, size_t *json_len, char *error, size_t error_cap) {
    static const char query_text[] =
        "SELECT name, nodeId FROM _ WHERE type = \"fsentry\" "
        "AND account = $ACCOUNT AND parentId = $PARENT";
    CBLQuery *query = get_directory_query(db, &db->list_children_query,
        query_text, account, parent_id, error, error_cap);
    if (!query) return -1;

    CBLError cbl_error = {0};
    CBLResultSet *results = CBLQuery_Execute(query, &cbl_error);
    if (!results) { set_error(error, error_cap, &cbl_error); return -1; }
    size_t capacity = 256, used = 0;
    char *buffer = (char *)malloc(capacity);
    if (!buffer) { CBLResultSet_Release(results); snprintf(error, error_cap, "out of memory"); return -1; }
    buffer[used++] = '['; int first = 1;
    while (CBLResultSet_Next(results)) {
        FLSliceResult row = FLValue_ToJSON((FLValue)CBLResultSet_ResultDict(results));
        size_t needed = used + row.size + 2;
        if (needed > capacity) {
            size_t next = capacity; while (next < needed) next *= 2;
            char *grown = (char *)realloc(buffer, next);
            if (!grown) { FLSliceResult_Release(row); free(buffer); CBLResultSet_Release(results); snprintf(error, error_cap, "out of memory"); return -1; }
            buffer = grown; capacity = next;
        }
        if (!first) buffer[used++] = ',';
        if (row.size) memcpy(buffer + used, row.buf, row.size);
        used += row.size; first = 0; FLSliceResult_Release(row);
    }
    buffer[used++] = ']'; buffer[used] = '\\0';
    CBLResultSet_Release(results);
    *json = buffer; *json_len = used; return 0;
}


int vs_cbl_get_json(vs_cbl_db *db, const char *document_id, char **json, size_t *json_len, char *error, size_t error_cap) {
    CBLError cbl_error = {0};
    const CBLDocument *document = CBLCollection_GetDocument(db->collection, slice_of(document_id), &cbl_error);
    if (!document) {
        if (cbl_error.code == 0) return 1;
        set_error(error, error_cap, &cbl_error);
        return -1;
    }
    FLSliceResult result = CBLDocument_CreateJSON(document);
    int rc = copy_slice(result, json, json_len);
    FLSliceResult_Release(result);
    CBLDocument_Release(document);
    if (rc != 0) {
        snprintf(error, error_cap, "out of memory");
        return -1;
    }
    return 0;
}

int vs_cbl_put_json(vs_cbl_db *db, const char *document_id, const char *json, size_t json_len, char *error, size_t error_cap) {
    CBLError cbl_error = {0};
    CBLDocument *document = CBLCollection_GetMutableDocument(db->collection, slice_of(document_id), &cbl_error);
    if (!document && cbl_error.code != 0) {
        set_error(error, error_cap, &cbl_error);
        return -1;
    }
    if (!document) document = CBLDocument_CreateWithID(slice_of(document_id));
    if (!document) {
        snprintf(error, error_cap, "could not allocate Couchbase Lite document");
        return -1;
    }
    FLSlice body = { json, json_len };
    if (!CBLDocument_SetJSON(document, body, &cbl_error)) {
        set_error(error, error_cap, &cbl_error);
        CBLDocument_Release(document);
        return -1;
    }
    if (!CBLCollection_SaveDocumentWithConcurrencyControl(db->collection, document, kCBLConcurrencyControlFailOnConflict, &cbl_error)) {
        set_error(error, error_cap, &cbl_error);
        CBLDocument_Release(document);
        return -1;
    }
    CBLDocument_Release(document);
    return 0;
}


int vs_cbl_put_json_with_blobs(vs_cbl_db *db, const char *document_id,
                               const char *json, size_t json_len,
                               vs_cbl_blob **blobs, size_t blob_count,
                               char *error, size_t error_cap) {
    if (!db || !document_id || (!json && json_len) || (blob_count && !blobs)) {
        snprintf(error, error_cap, "invalid blob document arguments");
        return -1;
    }

    CBLError cbl_error = {0};
    CBLDocument *document = CBLCollection_GetMutableDocument(
        db->collection, slice_of(document_id), &cbl_error);
    if (!document && cbl_error.code != 0) {
        set_error(error, error_cap, &cbl_error);
        return -1;
    }
    if (!document) document = CBLDocument_CreateWithID(slice_of(document_id));
    if (!document) {
        snprintf(error, error_cap, "could not allocate Couchbase Lite document");
        return -1;
    }

    FLSlice body = { json, json_len };
    if (!CBLDocument_SetJSON(document, body, &cbl_error)) {
        set_error(error, error_cap, &cbl_error);
        CBLDocument_Release(document);
        return -1;
    }

    size_t attached = 0;
    unsigned char *seen = blob_count ? (unsigned char *)calloc(blob_count, 1) : NULL;
    if (blob_count && !seen) {
        snprintf(error, error_cap, "out of memory tracking attached blob references");
        CBLDocument_Release(document);
        return -1;
    }
    FLMutableDict properties = CBLDocument_MutableProperties(document);
    FLMutableArray extents = FLMutableDict_GetMutableArray(properties, FLSTR("extents"));
    if (blob_count && !extents) {
        free(seen);
        snprintf(error, error_cap, "blob placeholders are missing from filesystem extents");
        CBLDocument_Release(document);
        return -1;
    }
    for (uint32_t i = 0; extents && i < FLArray_Count((FLArray)extents); ++i) {
        FLMutableDict extent = FLMutableArray_GetMutableDict(extents, i);
        if (!extent) continue;
        FLMutableDict blob_ref = FLMutableDict_GetMutableDict(extent, FLSTR("blob"));
        if (!blob_ref) continue;
        FLValue index_value = FLDict_Get((FLDict)blob_ref, FLSTR("__v_sftp_blob_index"));
        if (!index_value) continue;
        int64_t index = FLValue_AsInt(index_value);
        if (index < 0 || (uint64_t)index >= blob_count || !blobs[index] || !blobs[index]->blob) {
            free(seen);
            snprintf(error, error_cap, "filesystem extent contains an invalid prepared blob index");
            CBLDocument_Release(document);
            return -1;
        }
        FLSlot_SetBlob(FLMutableDict_Set(extent, FLSTR("blob")), blobs[index]->blob);
        if (!seen[index]) {
            seen[index] = 1;
            attached++;
        }
    }
    free(seen);
    if (attached != blob_count) {
        snprintf(error, error_cap, "prepared blob count does not match filesystem extent placeholders");
        CBLDocument_Release(document);
        return -1;
    }

    if (!CBLCollection_SaveDocumentWithConcurrencyControl(
            db->collection, document, kCBLConcurrencyControlFailOnConflict, &cbl_error)) {
        set_error(error, error_cap, &cbl_error);
        CBLDocument_Release(document);
        return -1;
    }
    CBLDocument_Release(document);
    return 0;
}

int vs_cbl_delete(vs_cbl_db *db, const char *document_id, char *error, size_t error_cap) {
    CBLError cbl_error = {0};
    const CBLDocument *document = CBLCollection_GetDocument(db->collection, slice_of(document_id), &cbl_error);
    if (!document) {
        if (cbl_error.code == 0) return 1;
        set_error(error, error_cap, &cbl_error);
        return -1;
    }
    int ok = CBLCollection_DeleteDocument(db->collection, document, &cbl_error);
    CBLDocument_Release(document);
    if (!ok) {
        set_error(error, error_cap, &cbl_error);
        return -1;
    }
    return 0;
}

int vs_cbl_blob_create(vs_cbl_db *db, const void *data, size_t data_len, char **json, size_t *json_len, char *error, size_t error_cap) {
    CBLError cbl_error = {0};
    FLSlice content = { data, data_len };
    CBLBlob *blob = CBLBlob_CreateWithData(FLSTR("application/octet-stream"), content);
    if (!blob) {
        snprintf(error, error_cap, "could not create Couchbase Lite blob");
        return -1;
    }
    if (!CBLDatabase_SaveBlob(db->database, blob, &cbl_error)) {
        set_error(error, error_cap, &cbl_error);
        CBLBlob_Release(blob);
        return -1;
    }
    FLStringResult result = CBLBlob_CreateJSON(blob);
    int rc = copy_slice(result, json, json_len);
    FLSliceResult_Release(result);
    CBLBlob_Release(blob);
    if (rc != 0) {
        snprintf(error, error_cap, "out of memory");
        return -1;
    }
    return 0;
}

int vs_cbl_blob_writer_open(vs_cbl_db *db, vs_cbl_blob_writer **out, char *error, size_t error_cap) {
    if (!db || !out) {
        snprintf(error, error_cap, "invalid blob writer arguments");
        return -1;
    }
    CBLError cbl_error = {0};
    CBLBlobWriteStream *stream = CBLBlobWriter_Create(db->database, &cbl_error);
    if (!stream) {
        set_error(error, error_cap, &cbl_error);
        return -1;
    }
    vs_cbl_blob_writer *writer = (vs_cbl_blob_writer *)calloc(1, sizeof(vs_cbl_blob_writer));
    if (!writer) {
        CBLBlobWriter_Close(stream);
        snprintf(error, error_cap, "out of memory creating blob writer");
        return -1;
    }
    writer->stream = stream;
    *out = writer;
    return 0;
}

int vs_cbl_blob_writer_write(vs_cbl_blob_writer *writer, const void *data, size_t data_len, char *error, size_t error_cap) {
    if (!writer || !writer->stream || (!data && data_len > 0)) {
        snprintf(error, error_cap, "invalid blob writer state or input");
        return -1;
    }
    CBLError cbl_error = {0};
    if (!CBLBlobWriter_Write(writer->stream, data, data_len, &cbl_error)) {
        set_error(error, error_cap, &cbl_error);
        return -1;
    }
    return 0;
}

int vs_cbl_blob_writer_finish(vs_cbl_db *db, vs_cbl_blob_writer *writer, char **json, size_t *json_len, char *error, size_t error_cap) {
    if (!db || !writer || !writer->stream || !json || !json_len) {
        snprintf(error, error_cap, "invalid blob writer finish arguments");
        if (writer) vs_cbl_blob_writer_close(writer);
        return -1;
    }
    *json = NULL;
    *json_len = 0;
    CBLBlobWriteStream *stream = writer->stream;
    writer->stream = NULL;
    CBLBlob *blob = CBLBlob_CreateWithStream(FLSTR("application/octet-stream"), stream);
    if (!blob) {
        CBLBlobWriter_Close(stream);
        free(writer);
        snprintf(error, error_cap, "could not finish Couchbase Lite blob stream");
        return -1;
    }
    CBLError cbl_error = {0};
    if (!CBLDatabase_SaveBlob(db->database, blob, &cbl_error)) {
        set_error(error, error_cap, &cbl_error);
        CBLBlob_Release(blob);
        free(writer);
        return -1;
    }
    FLStringResult result = CBLBlob_CreateJSON(blob);
    int rc = copy_slice(result, json, json_len);
    FLSliceResult_Release(result);
    CBLBlob_Release(blob);
    free(writer);
    if (rc != 0) {
        snprintf(error, error_cap, "out of memory");
        return -1;
    }
    return 0;
}


int vs_cbl_blob_writer_finish_object(vs_cbl_blob_writer *writer, vs_cbl_blob **out,
                                     char *error, size_t error_cap) {
    if (!writer || !writer->stream || !out) {
        snprintf(error, error_cap, "invalid retained blob writer arguments");
        if (writer) vs_cbl_blob_writer_close(writer);
        return -1;
    }
    *out = NULL;
    CBLBlobWriteStream *stream = writer->stream;
    writer->stream = NULL;
    CBLBlob *blob = CBLBlob_CreateWithStream(FLSTR("application/octet-stream"), stream);
    if (!blob) {
        CBLBlobWriter_Close(stream);
        free(writer);
        snprintf(error, error_cap, "could not finish Couchbase Lite blob stream");
        return -1;
    }
    vs_cbl_blob *retained = (vs_cbl_blob *)calloc(1, sizeof(vs_cbl_blob));
    if (!retained) {
        CBLBlob_Release(blob);
        free(writer);
        snprintf(error, error_cap, "out of memory retaining Couchbase Lite blob");
        return -1;
    }
    retained->blob = blob;
    *out = retained;
    free(writer);
    return 0;
}

vs_cbl_blob *vs_cbl_blob_retain(vs_cbl_blob *blob) {
    if (!blob || !blob->blob) return NULL;
    vs_cbl_blob *retained = (vs_cbl_blob *)calloc(1, sizeof(vs_cbl_blob));
    if (!retained) return NULL;
    retained->blob = (CBLBlob *)CBLBlob_Retain(blob->blob);
    return retained;
}

void vs_cbl_blob_release(vs_cbl_blob *blob) {
    if (!blob) return;
    if (blob->blob) CBLBlob_Release(blob->blob);
    free(blob);
}

void vs_cbl_blob_writer_close(vs_cbl_blob_writer *writer) {
    if (!writer) return;
    if (writer->stream) CBLBlobWriter_Close(writer->stream);
    free(writer);
}

int vs_cbl_reader_open(vs_cbl_db *db, const char *document_id, vs_cbl_reader **out, char **json, size_t *json_len, char *error, size_t error_cap) {
    CBLError cbl_error = {0};
    const CBLDocument *document = CBLCollection_GetDocument(db->collection, slice_of(document_id), &cbl_error);
    if (!document) {
        if (cbl_error.code == 0) return 1;
        set_error(error, error_cap, &cbl_error);
        return -1;
    }
    FLSliceResult result = CBLDocument_CreateJSON(document);
    if (copy_slice(result, json, json_len) != 0) {
        FLSliceResult_Release(result);
        CBLDocument_Release(document);
        snprintf(error, error_cap, "out of memory");
        return -1;
    }
    FLSliceResult_Release(result);
    vs_cbl_reader *reader = (vs_cbl_reader *)calloc(1, sizeof(vs_cbl_reader));
    if (!reader) {
        free(*json);
        *json = NULL;
        CBLDocument_Release(document);
        snprintf(error, error_cap, "out of memory");
        return -1;
    }
    reader->document = document;
    *out = reader;
    return 0;
}

int vs_cbl_reader_read(vs_cbl_reader *reader, uint64_t chunk_index, uint64_t offset, void *dst, size_t length, char *error, size_t error_cap) {
    FLDict properties = CBLDocument_Properties(reader->document);
    const CBLBlob *blob = NULL;
    FLValue blob_value = NULL;
    uint64_t blob_offset = 0;
    int extent_found = 0;

    // New documents store sorted sparse extents. One native read can span
    // multiple logical chunks in the same blob, avoiding a stream open per
    // 32 KiB chunk. Legacy chunk maps remain supported below.
    FLArray extents = FLValue_AsArray(FLDict_Get(properties, FLSTR("extents")));
    if (extents) {
        uint32_t low = 0;
        uint32_t high = FLArray_Count(extents);
        while (low < high) {
            uint32_t mid = low + (high - low) / 2;
            FLDict extent = FLValue_AsDict(FLArray_Get(extents, mid));
            if (!extent) {
                snprintf(error, error_cap, "invalid file blob extent");
                return -1;
            }
            int64_t start = FLValue_AsInt(FLDict_Get(extent, FLSTR("start")));
            int64_t count = FLValue_AsInt(FLDict_Get(extent, FLSTR("count")));
            int64_t base_offset = FLValue_AsInt(FLDict_Get(extent, FLSTR("offset")));
            if (start < 0 || count <= 0 || start > INT64_MAX - count || base_offset < 0) {
                snprintf(error, error_cap, "invalid file blob extent bounds");
                return -1;
            }
            uint64_t extent_start = (uint64_t)start;
            uint64_t extent_end = extent_start + (uint64_t)count;
            if (chunk_index < extent_start) {
                high = mid;
            } else if (chunk_index >= extent_end) {
                low = mid + 1;
            } else {
                blob_value = FLDict_Get(extent, FLSTR("blob"));
                blob = FLValue_GetBlob(blob_value);
                if (!blob) {
                    snprintf(error, error_cap, "file blob extent has no valid blob");
                    return -1;
                }
                uint64_t relative = chunk_index - extent_start;
                if (relative > (uint64_t)INT64_MAX / VS_CBL_CHUNK_SIZE) {
                    snprintf(error, error_cap, "file blob extent offset exceeds supported range");
                    return -1;
                }
                uint64_t delta = relative * VS_CBL_CHUNK_SIZE;
                if (delta > (uint64_t)(INT64_MAX - base_offset)) {
                    snprintf(error, error_cap, "file blob extent offset exceeds supported range");
                    return -1;
                }
                blob_offset = (uint64_t)base_offset + delta;
                extent_found = 1;
                break;
            }
        }
    }

    if (!extent_found) {
        FLValue chunks_value = FLDict_Get(properties, FLSTR("chunks"));
        FLDict chunks = FLValue_AsDict(chunks_value);
        if (!chunks) return 0;
        char index_key[32];
        int key_length = snprintf(index_key, sizeof(index_key), "%llu", (unsigned long long)chunk_index);
        if (key_length <= 0 || (size_t)key_length >= sizeof(index_key)) return 0;
        FLSlice key = { index_key, (size_t)key_length };
        FLValue chunk_value = FLDict_Get(chunks, key);
        if (!chunk_value) return 0;
        blob_value = chunk_value;
        blob = FLValue_GetBlob(chunk_value);
        if (!blob) {
            // Transitional shared-blob chunk references from the first
            // coalescing format remain readable as well.
            FLDict chunk_dict = FLValue_AsDict(chunk_value);
            if (!chunk_dict) return 0;
            blob_value = FLDict_Get(chunk_dict, FLSTR("blob"));
            blob = FLValue_GetBlob(blob_value);
            int64_t signed_offset = FLValue_AsInt(FLDict_Get(chunk_dict, FLSTR("offset")));
            if (signed_offset < 0) {
                snprintf(error, error_cap, "invalid negative blob offset");
                return -1;
            }
            blob_offset = (uint64_t)signed_offset;
        }
    }

    if (!blob) return 0;
    if (offset > INT64_MAX || blob_offset > (uint64_t)(INT64_MAX - (int64_t)offset)) {
        snprintf(error, error_cap, "blob read offset exceeds supported range");
        return -1;
    }
    uint64_t read_offset = blob_offset + offset;
    CBLError cbl_error = {0};
    if (!reader->stream || reader->blob_value != blob_value) {
        if (reader->stream) CBLBlobReader_Close(reader->stream);
        reader->stream = NULL;
        reader->blob_value = NULL;
        reader->stream_position_valid = 0;
        reader->stream = CBLBlob_OpenContentStream(blob, &cbl_error);
        if (!reader->stream) {
            set_error(error, error_cap, &cbl_error);
            return -1;
        }
        reader->blob_value = blob_value;
        reader->stream_offset = 0;
        reader->stream_position_valid = 1;
    }
    if (!reader->stream_position_valid || reader->stream_offset != read_offset) {
        if (CBLBlobReader_Seek(reader->stream, (int64_t)read_offset, kCBLSeekModeFromStart, &cbl_error) < 0) {
            set_error(error, error_cap, &cbl_error);
            reader->stream_position_valid = 0;
            return -1;
        }
        reader->stream_offset = read_offset;
        reader->stream_position_valid = 1;
    }
    int n = CBLBlobReader_Read(reader->stream, dst, length, &cbl_error);
    if (n < 0) {
        set_error(error, error_cap, &cbl_error);
        reader->stream_position_valid = 0;
        return -1;
    }
    reader->stream_offset = read_offset + (uint64_t)n;
    return n;
}

void vs_cbl_reader_close(vs_cbl_reader *reader) {
    if (!reader) return;
    if (reader->stream) CBLBlobReader_Close(reader->stream);
    CBLDocument_Release(reader->document);
    free(reader);
}

void vs_cbl_free(void *ptr) { free(ptr); }


// Append a fragment to a growable JSON buffer, preserving a trailing NUL.
static int append_json_bytes(char **buffer, size_t *used, size_t *capacity,
                             const void *data, size_t length) {
    if (length > (size_t)-1 - *used - 1) return -1;
    size_t needed = *used + length + 1;
    if (needed > *capacity) {
        size_t next = *capacity ? *capacity : 512;
        while (next < needed) {
            if (next > (size_t)-1 / 2) { next = needed; break; }
            next *= 2;
        }
        char *grown = (char *)realloc(*buffer, next);
        if (!grown) return -1;
        *buffer = grown;
        *capacity = next;
    }
    if (length) memcpy(*buffer + *used, data, length);
    *used += length;
    (*buffer)[*used] = '\0';
    return 0;
}

// Append only the fields consumed by storage.Metadata. Avoid serialising and
// decoding chunk maps, blob extents, directory children and writer state for
// every child in a readdir response.
static int append_node_metadata_json(char **buffer, size_t *used, size_t *capacity,
                                     const CBLDocument *document) {
    static const char *fields[] = {
        "type", "account", "id", "parentId", "name", "directory",
        "mode", "uid", "gid", "size", "modTime", "accessTime",
        "changeTime", "revision"
    };
    FLDict properties = CBLDocument_Properties(document);
    int first = 1;
    if (append_json_bytes(buffer, used, capacity, "{", 1) != 0) return -1;
    for (size_t i = 0; i < sizeof(fields) / sizeof(fields[0]); ++i) {
        FLValue value = FLDict_Get(properties, slice_of(fields[i]));
        if (!value) continue; // Preserve Go's zero value for absent legacy fields.
        if (!first && append_json_bytes(buffer, used, capacity, ",", 1) != 0) return -1;
        if (append_json_bytes(buffer, used, capacity, "\"", 1) != 0 ||
            append_json_bytes(buffer, used, capacity, fields[i], strlen(fields[i])) != 0 ||
            append_json_bytes(buffer, used, capacity, "\":", 2) != 0) return -1;
        FLSliceResult value_json = FLValue_ToJSON(value);
        if (!value_json.buf) return -1;
        int rc = append_json_bytes(buffer, used, capacity, value_json.buf, value_json.size);
        FLSliceResult_Release(value_json);
        if (rc != 0) return -1;
        first = 0;
    }
    return append_json_bytes(buffer, used, capacity, "}", 1);
}

// Query indexed directory entries once, then resolve their node documents
// inside C. This keeps one CGo boundary without asking SQL++ to self-join
// and materialize every document as a joined query result.
int vs_cbl_list_children_with_nodes(vs_cbl_db *db, const char *account, const char *parent_id,
                                    char **json, size_t *json_len, char *error, size_t error_cap) {
    if (!db || !account || !parent_id || !json || !json_len) {
        snprintf(error, error_cap, "invalid directory node query arguments");
        return -1;
    }
    const char *allowed = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789:_-";
    for (const char *p = account; *p; ++p) {
        if (!strchr(allowed, *p)) {
            snprintf(error, error_cap, "invalid account identifier for directory query");
            return -1;
        }
    }
    for (const char *p = parent_id; *p; ++p) {
        if (!strchr(allowed, *p)) {
            snprintf(error, error_cap, "invalid parent identifier for directory query");
            return -1;
        }
    }

    static const char query_text[] =
        "SELECT entry.name AS name, entry.nodeId AS nodeId "
        "FROM _ AS entry "
        "WHERE entry.type = \"fsentry\" AND entry.account = $ACCOUNT AND entry.parentId = $PARENT";

    CBLQuery *query = get_directory_query(db, &db->list_children_with_nodes_query,
        query_text, account, parent_id, error, error_cap);
    if (!query) return -1;
    CBLError cbl_error = {0};
    CBLResultSet *results = CBLQuery_Execute(query, &cbl_error);
    if (!results) {
        set_error(error, error_cap, &cbl_error);
        return -1;
    }

    size_t capacity = 512, used = 0;
    char *buffer = (char *)malloc(capacity);
    if (!buffer) {
        CBLResultSet_Release(results);
        snprintf(error, error_cap, "out of memory");
        return -1;
    }
    buffer[0] = '\0';
    int status = append_json_bytes(&buffer, &used, &capacity, "[", 1);
    int first = 1;
    while (status == 0 && CBLResultSet_Next(results)) {
        FLDict row = CBLResultSet_ResultDict(results);
        FLValue name = FLDict_Get(row, FLSTR("name"));
        FLValue node_id = FLDict_Get(row, FLSTR("nodeId"));
        if (!name || !node_id || FLValue_GetType(node_id) != kFLString) {
            snprintf(error, error_cap, "directory query returned an invalid entry row");
            status = -1;
            break;
        }

        const CBLDocument *document = CBLCollection_GetDocument(
            db->collection, FLValue_AsString(node_id), &cbl_error);
        if (!document) {
            if (cbl_error.code != 0) set_error(error, error_cap, &cbl_error);
            else snprintf(error, error_cap, "directory entry references a missing node document");
            status = -1;
            break;
        }

        FLSliceResult name_json = FLValue_ToJSON(name);
        FLSliceResult node_id_json = FLValue_ToJSON(node_id);
        if (!name_json.buf || !node_id_json.buf) {
            if (name_json.buf) FLSliceResult_Release(name_json);
            if (node_id_json.buf) FLSliceResult_Release(node_id_json);
            CBLDocument_Release(document);
            snprintf(error, error_cap, "failed to encode directory entry JSON");
            status = -1;
            break;
        }

        if (!first) status = append_json_bytes(&buffer, &used, &capacity, ",", 1);
        if (status == 0) status = append_json_bytes(&buffer, &used, &capacity, "{\"name\":", 8);
        if (status == 0) status = append_json_bytes(&buffer, &used, &capacity, name_json.buf, name_json.size);
        if (status == 0) status = append_json_bytes(&buffer, &used, &capacity, ",\"nodeId\":", 10);
        if (status == 0) status = append_json_bytes(&buffer, &used, &capacity, node_id_json.buf, node_id_json.size);
        if (status == 0) status = append_json_bytes(&buffer, &used, &capacity, ",\"node\":", 8);
        if (status == 0) status = append_node_metadata_json(&buffer, &used, &capacity, document);
        if (status == 0) status = append_json_bytes(&buffer, &used, &capacity, "}", 1);

        FLSliceResult_Release(name_json);
        FLSliceResult_Release(node_id_json);
        CBLDocument_Release(document);
        first = 0;
    }
    if (status == 0) status = append_json_bytes(&buffer, &used, &capacity, "]", 1);
    CBLResultSet_Release(results);
    if (status != 0) {
        free(buffer);
        if (!error || error_cap == 0 || error[0] == '\0') snprintf(error, error_cap, "out of memory building directory JSON");
        return -1;
    }
    *json = buffer;
    *json_len = used;
    return 0;
}

/* Experimental JOIN path; production listing continues to use native projection. */
int vs_cbl_list_children_join(vs_cbl_db *db, const char *account, const char *parent_id,
                              char **json, size_t *json_len, char *error, size_t error_cap) {
    static const char query_text[] =
        "SELECT entry.name AS name, entry.nodeId AS nodeId, node AS node "
        "FROM _ AS entry JOIN _ AS node ON KEYS entry.nodeId "
        "WHERE entry.type = \"fsentry\" AND entry.account = $ACCOUNT AND entry.parentId = $PARENT";
    CBLQuery *query = get_directory_query(db, &db->list_children_join_query,
        query_text, account, parent_id, error, error_cap);
    if (!query) return -1;
    CBLError cbl_error = {0};
    CBLResultSet *results = CBLQuery_Execute(query, &cbl_error);
    if (!results) { set_error(error, error_cap, &cbl_error); return -1; }
    size_t capacity = 512, used = 0;
    char *buffer = (char *)malloc(capacity);
    if (!buffer) { CBLResultSet_Release(results); snprintf(error, error_cap, "out of memory"); return -1; }
    buffer[used++] = '[';
    int first = 1;
    while (CBLResultSet_Next(results)) {
        FLSliceResult row = FLValue_ToJSON((FLValue)CBLResultSet_ResultDict(results));
        if (!row.buf) { free(buffer); CBLResultSet_Release(results); snprintf(error, error_cap, "failed to encode joined directory row"); return -1; }
        size_t needed = used + row.size + 2;
        if (needed > capacity) {
            size_t next = capacity;
            while (next < needed) { if (next > (size_t)-1 / 2) { next = needed; break; } next *= 2; }
            char *grown = (char *)realloc(buffer, next);
            if (!grown) { FLSliceResult_Release(row); free(buffer); CBLResultSet_Release(results); snprintf(error, error_cap, "out of memory"); return -1; }
            buffer = grown; capacity = next;
        }
        if (!first) buffer[used++] = ',';
        memcpy(buffer + used, row.buf, row.size);
        used += row.size;
        first = 0;
        FLSliceResult_Release(row);
    }
    buffer[used++] = ']';
    buffer[used] = '\0';
    CBLResultSet_Release(results);
    *json = buffer; *json_len = used;
    return 0;
}
