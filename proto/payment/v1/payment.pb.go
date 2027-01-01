package paymentv1

import (
	protoreflect "google.golang.org/protobuf/reflect/protoreflect"
	protoimpl "google.golang.org/protobuf/runtime/protoimpl"
	reflect "reflect"
	sync "sync"
	unsafe "unsafe"
)

const (
	_ = protoimpl.EnforceVersion(20 - protoimpl.MinVersion)

	_ = protoimpl.EnforceVersion(protoimpl.MaxVersion - 20)
)

type CreateSnapTransactionRequest struct {
	state       protoimpl.MessageState `protogen:"open.v1"`
	OrderId     string                 `protobuf:"bytes,1,opt,name=order_id,json=orderId,proto3" json:"order_id,omitempty"`
	PatientId   string                 `protobuf:"bytes,2,opt,name=patient_id,json=patientId,proto3" json:"patient_id,omitempty"`
	GrossAmount int64                  `protobuf:"varint,3,opt,name=gross_amount,json=grossAmount,proto3" json:"gross_amount,omitempty"`

	Target        isCreateSnapTransactionRequest_Target `protobuf_oneof:"target"`
	CustomerName  string                                `protobuf:"bytes,7,opt,name=customer_name,json=customerName,proto3" json:"customer_name,omitempty"`
	CustomerEmail string                                `protobuf:"bytes,8,opt,name=customer_email,json=customerEmail,proto3" json:"customer_email,omitempty"`
	CustomerPhone string                                `protobuf:"bytes,9,opt,name=customer_phone,json=customerPhone,proto3" json:"customer_phone,omitempty"`
	unknownFields protoimpl.UnknownFields
	sizeCache     protoimpl.SizeCache
}

func (x *CreateSnapTransactionRequest) Reset() {
	*x = CreateSnapTransactionRequest{}
	mi := &file_proto_payment_v1_payment_proto_msgTypes[0]
	ms := protoimpl.X.MessageStateOf(protoimpl.Pointer(x))
	ms.StoreMessageInfo(mi)
}

func (x *CreateSnapTransactionRequest) String() string {
	return protoimpl.X.MessageStringOf(x)
}

func (*CreateSnapTransactionRequest) ProtoMessage() {}

func (x *CreateSnapTransactionRequest) ProtoReflect() protoreflect.Message {
	mi := &file_proto_payment_v1_payment_proto_msgTypes[0]
	if x != nil {
		ms := protoimpl.X.MessageStateOf(protoimpl.Pointer(x))
		if ms.LoadMessageInfo() == nil {
			ms.StoreMessageInfo(mi)
		}
		return ms
	}
	return mi.MessageOf(x)
}

func (*CreateSnapTransactionRequest) Descriptor() ([]byte, []int) {
	return file_proto_payment_v1_payment_proto_rawDescGZIP(), []int{0}
}

func (x *CreateSnapTransactionRequest) GetOrderId() string {
	if x != nil {
		return x.OrderId
	}
	return ""
}

func (x *CreateSnapTransactionRequest) GetPatientId() string {
	if x != nil {
		return x.PatientId
	}
	return ""
}

func (x *CreateSnapTransactionRequest) GetGrossAmount() int64 {
	if x != nil {
		return x.GrossAmount
	}
	return 0
}

func (x *CreateSnapTransactionRequest) GetTarget() isCreateSnapTransactionRequest_Target {
	if x != nil {
		return x.Target
	}
	return nil
}

func (x *CreateSnapTransactionRequest) GetBookingId() string {
	if x != nil {
		if x, ok := x.Target.(*CreateSnapTransactionRequest_BookingId); ok {
			return x.BookingId
		}
	}
	return ""
}

func (x *CreateSnapTransactionRequest) GetConsultationId() string {
	if x != nil {
		if x, ok := x.Target.(*CreateSnapTransactionRequest_ConsultationId); ok {
			return x.ConsultationId
		}
	}
	return ""
}

func (x *CreateSnapTransactionRequest) GetAmbulanceRequestId() string {
	if x != nil {
		if x, ok := x.Target.(*CreateSnapTransactionRequest_AmbulanceRequestId); ok {
			return x.AmbulanceRequestId
		}
	}
	return ""
}

func (x *CreateSnapTransactionRequest) GetCustomerName() string {
	if x != nil {
		return x.CustomerName
	}
	return ""
}

func (x *CreateSnapTransactionRequest) GetCustomerEmail() string {
	if x != nil {
		return x.CustomerEmail
	}
	return ""
}

func (x *CreateSnapTransactionRequest) GetCustomerPhone() string {
	if x != nil {
		return x.CustomerPhone
	}
	return ""
}

type isCreateSnapTransactionRequest_Target interface {
	isCreateSnapTransactionRequest_Target()
}

type CreateSnapTransactionRequest_BookingId struct {
	BookingId string `protobuf:"bytes,4,opt,name=booking_id,json=bookingId,proto3,oneof"`
}

type CreateSnapTransactionRequest_ConsultationId struct {
	ConsultationId string `protobuf:"bytes,5,opt,name=consultation_id,json=consultationId,proto3,oneof"`
}

type CreateSnapTransactionRequest_AmbulanceRequestId struct {
	AmbulanceRequestId string `protobuf:"bytes,6,opt,name=ambulance_request_id,json=ambulanceRequestId,proto3,oneof"`
}

func (*CreateSnapTransactionRequest_BookingId) isCreateSnapTransactionRequest_Target() {}

func (*CreateSnapTransactionRequest_ConsultationId) isCreateSnapTransactionRequest_Target() {}

func (*CreateSnapTransactionRequest_AmbulanceRequestId) isCreateSnapTransactionRequest_Target() {}

type CreateSnapTransactionResponse struct {
	state         protoimpl.MessageState `protogen:"open.v1"`
	OrderId       string                 `protobuf:"bytes,1,opt,name=order_id,json=orderId,proto3" json:"order_id,omitempty"`
	Token         string                 `protobuf:"bytes,2,opt,name=token,proto3" json:"token,omitempty"`
	RedirectUrl   string                 `protobuf:"bytes,3,opt,name=redirect_url,json=redirectUrl,proto3" json:"redirect_url,omitempty"`
	unknownFields protoimpl.UnknownFields
	sizeCache     protoimpl.SizeCache
}

func (x *CreateSnapTransactionResponse) Reset() {
	*x = CreateSnapTransactionResponse{}
	mi := &file_proto_payment_v1_payment_proto_msgTypes[1]
	ms := protoimpl.X.MessageStateOf(protoimpl.Pointer(x))
	ms.StoreMessageInfo(mi)
}

func (x *CreateSnapTransactionResponse) String() string {
	return protoimpl.X.MessageStringOf(x)
}

func (*CreateSnapTransactionResponse) ProtoMessage() {}

func (x *CreateSnapTransactionResponse) ProtoReflect() protoreflect.Message {
	mi := &file_proto_payment_v1_payment_proto_msgTypes[1]
	if x != nil {
		ms := protoimpl.X.MessageStateOf(protoimpl.Pointer(x))
		if ms.LoadMessageInfo() == nil {
			ms.StoreMessageInfo(mi)
		}
		return ms
	}
	return mi.MessageOf(x)
}

func (*CreateSnapTransactionResponse) Descriptor() ([]byte, []int) {
	return file_proto_payment_v1_payment_proto_rawDescGZIP(), []int{1}
}

func (x *CreateSnapTransactionResponse) GetOrderId() string {
	if x != nil {
		return x.OrderId
	}
	return ""
}

func (x *CreateSnapTransactionResponse) GetToken() string {
	if x != nil {
		return x.Token
	}
	return ""
}

func (x *CreateSnapTransactionResponse) GetRedirectUrl() string {
	if x != nil {
		return x.RedirectUrl
	}
	return ""
}

var File_proto_payment_v1_payment_proto protoreflect.FileDescriptor

const file_proto_payment_v1_payment_proto_rawDesc = "" +
	"\n" +
	"\x1eproto/payment/v1/payment.proto\x12\n" +
	"payment.v1\"\xf8\x02\n" +
	"\x1cCreateSnapTransactionRequest\x12\x19\n" +
	"\border_id\x18\x01 \x01(\tR\aorderId\x12\x1d\n" +
	"\n" +
	"patient_id\x18\x02 \x01(\tR\tpatientId\x12!\n" +
	"\fgross_amount\x18\x03 \x01(\x03R\vgrossAmount\x12\x1f\n" +
	"\n" +
	"booking_id\x18\x04 \x01(\tH\x00R\tbookingId\x12)\n" +
	"\x0fconsultation_id\x18\x05 \x01(\tH\x00R\x0econsultationId\x122\n" +
	"\x14ambulance_request_id\x18\x06 \x01(\tH\x00R\x12ambulanceRequestId\x12#\n" +
	"\rcustomer_name\x18\a \x01(\tR\fcustomerName\x12%\n" +
	"\x0ecustomer_email\x18\b \x01(\tR\rcustomerEmail\x12%\n" +
	"\x0ecustomer_phone\x18\t \x01(\tR\rcustomerPhoneB\b\n" +
	"\x06target\"s\n" +
	"\x1dCreateSnapTransactionResponse\x12\x19\n" +
	"\border_id\x18\x01 \x01(\tR\aorderId\x12\x14\n" +
	"\x05token\x18\x02 \x01(\tR\x05token\x12!\n" +
	"\fredirect_url\x18\x03 \x01(\tR\vredirectUrl2~\n" +
	"\x0ePaymentService\x12l\n" +
	"\x15CreateSnapTransaction\x12(.payment.v1.CreateSnapTransactionRequest\x1a).payment.v1.CreateSnapTransactionResponseB;Z9github.com/bridge-care/backend/proto/payment/v1;paymentv1b\x06proto3"

var (
	file_proto_payment_v1_payment_proto_rawDescOnce sync.Once
	file_proto_payment_v1_payment_proto_rawDescData []byte
)

func file_proto_payment_v1_payment_proto_rawDescGZIP() []byte {
	file_proto_payment_v1_payment_proto_rawDescOnce.Do(func() {
		file_proto_payment_v1_payment_proto_rawDescData = protoimpl.X.CompressGZIP(unsafe.Slice(unsafe.StringData(file_proto_payment_v1_payment_proto_rawDesc), len(file_proto_payment_v1_payment_proto_rawDesc)))
	})
	return file_proto_payment_v1_payment_proto_rawDescData
}

var file_proto_payment_v1_payment_proto_msgTypes = make([]protoimpl.MessageInfo, 2)
var file_proto_payment_v1_payment_proto_goTypes = []any{
	(*CreateSnapTransactionRequest)(nil),
	(*CreateSnapTransactionResponse)(nil),
}
var file_proto_payment_v1_payment_proto_depIdxs = []int32{
	0,
	1,
	1,
	0,
	0,
	0,
	0,
}

func init() { file_proto_payment_v1_payment_proto_init() }
func file_proto_payment_v1_payment_proto_init() {
	if File_proto_payment_v1_payment_proto != nil {
		return
	}
	file_proto_payment_v1_payment_proto_msgTypes[0].OneofWrappers = []any{
		(*CreateSnapTransactionRequest_BookingId)(nil),
		(*CreateSnapTransactionRequest_ConsultationId)(nil),
		(*CreateSnapTransactionRequest_AmbulanceRequestId)(nil),
	}
	type x struct{}
	out := protoimpl.TypeBuilder{
		File: protoimpl.DescBuilder{
			GoPackagePath: reflect.TypeOf(x{}).PkgPath(),
			RawDescriptor: unsafe.Slice(unsafe.StringData(file_proto_payment_v1_payment_proto_rawDesc), len(file_proto_payment_v1_payment_proto_rawDesc)),
			NumEnums:      0,
			NumMessages:   2,
			NumExtensions: 0,
			NumServices:   1,
		},
		GoTypes:           file_proto_payment_v1_payment_proto_goTypes,
		DependencyIndexes: file_proto_payment_v1_payment_proto_depIdxs,
		MessageInfos:      file_proto_payment_v1_payment_proto_msgTypes,
	}.Build()
	File_proto_payment_v1_payment_proto = out.File
	file_proto_payment_v1_payment_proto_goTypes = nil
	file_proto_payment_v1_payment_proto_depIdxs = nil
}
