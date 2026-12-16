#include "native.h"
#include <cbl/CouchbaseLite.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

struct vs_cbl_db {
    CBLDatabase *database;
    CBLCollection *collection;
};

struct vs_cbl_reader {
    const CBLDocument *document;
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

int vs_cbl_open(const char *directory, const char *name, vs_cbl_db **out, char *error, size_t error_cap) {
    CBLError cbl_error = {0};
    CBLDatabaseConfiguration config = CBLDatabaseConfiguration_Default();
    config.directory = slice_of(directory);
    config.fullSync = true;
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
    handle->database = database;
    handle->collection = collection;
    *out = handle;
    return 0;
}

int vs_cbl_close(vs_cbl_db *db, char *error, size_t error_cap) {
    if (!db) return 0;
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
    FLValue chunks_value = FLDict_Get(properties, FLSTR("chunks"));
    FLDict chunks = FLValue_AsDict(chunks_value);
    if (!chunks) return 0;
    char index_key[32];
    int key_length = snprintf(index_key, sizeof(index_key), "%llu", (unsigned long long)chunk_index);
    if (key_length <= 0 || (size_t)key_length >= sizeof(index_key)) return 0;
    FLSlice key = { index_key, (size_t)key_length };
    FLValue chunk_value = FLDict_Get(chunks, key);
    if (!chunk_value) return 0;
    const CBLBlob *blob = FLValue_GetBlob(chunk_value);
    uint64_t blob_offset = 0;
    if (!blob) {
        // New coalesced-chunk representation: each logical chunk references
        // one shared blob plus its byte offset. Legacy direct blob references
        // remain readable without migration.
        FLDict chunk_dict = FLValue_AsDict(chunk_value);
        if (!chunk_dict) return 0;
        FLValue blob_value = FLDict_Get(chunk_dict, FLSTR("blob"));
        blob = FLValue_GetBlob(blob_value);
        int64_t signed_offset = FLValue_AsInt(FLDict_Get(chunk_dict, FLSTR("offset")));
        if (signed_offset < 0) {
            snprintf(error, error_cap, "invalid negative blob offset");
            return -1;
        }
        blob_offset = (uint64_t)signed_offset;
    }
    if (!blob) return 0;
    if (offset > INT64_MAX || blob_offset > (uint64_t)(INT64_MAX - (int64_t)offset)) {
        snprintf(error, error_cap, "blob read offset exceeds supported range");
        return -1;
    }
    CBLError cbl_error = {0};
    CBLBlobReadStream *stream = CBLBlob_OpenContentStream(blob, &cbl_error);
    if (!stream) {
        set_error(error, error_cap, &cbl_error);
        return -1;
    }
    if (CBLBlobReader_Seek(stream, (int64_t)(blob_offset + offset), kCBLSeekModeFromStart, &cbl_error) < 0) {
        set_error(error, error_cap, &cbl_error);
        CBLBlobReader_Close(stream);
        return -1;
    }
    int n = CBLBlobReader_Read(stream, dst, length, &cbl_error);
    CBLBlobReader_Close(stream);
    if (n < 0) {
        set_error(error, error_cap, &cbl_error);
        return -1;
    }
    return n;
}

void vs_cbl_reader_close(vs_cbl_reader *reader) {
    if (!reader) return;
    CBLDocument_Release(reader->document);
    free(reader);
}

void vs_cbl_free(void *ptr) { free(ptr); }
